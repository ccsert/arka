package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	Name         string  `json:"name"`
	Status       int     `json:"expected_status"`
	Requests     int     `json:"requests"`
	Samples      int     `json:"samples"`
	ElapsedMS    float64 `json:"elapsed_ms"`
	OpsPerSecond float64 `json:"ops_per_second"`
	P50MS        float64 `json:"p50_ms"`
	P95MS        float64 `json:"p95_ms"`
	P99MS        float64 `json:"p99_ms"`
}

func summarize(name string, status, requests int, samples []time.Duration, elapsed time.Duration) result {
	r := result{Name: name, Status: status, Requests: requests, Samples: len(samples), ElapsedMS: millis(elapsed)}
	if len(samples) > 0 {
		slices.Sort(samples)
		percentile := func(p int) float64 {
			return millis(samples[(len(samples)*p+99)/100-1])
		}
		r.P50MS, r.P95MS, r.P99MS = percentile(50), percentile(95), percentile(99)
		r.OpsPerSecond = float64(len(samples)) / elapsed.Seconds()
	}
	return r
}

func millis(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

type requester struct {
	client *http.Client
	token  string
	base   string
}

func (t requester) request(ctx context.Context, method, path, etag string, size int64,
	body io.Reader, expected int, read func(io.Reader) error) (string, error) {
	req, err := http.NewRequestWithContext(ctx, method, t.base+path, body)
	if err != nil {
		return "", err
	}
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if body != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != expected {
		return "", fmt.Errorf("%s %s: expected %d, got %d", method, path, expected, resp.StatusCode)
	}
	if read != nil {
		if err := read(resp.Body); err != nil {
			return "", err
		}
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.Header.Get("ETag"), err
}

func hotIndex(ctx context.Context, target requester, cfg config) ([]result, string, error) {
	etag, err := target.request(ctx, http.MethodGet, cfg.IndexPath, "", 0, nil, http.StatusOK, nil)
	if err != nil {
		return nil, "", fmt.Errorf("prime index: %w", err)
	}
	tag := strings.TrimPrefix(etag, "W/")
	if len(tag) < 2 || !strings.HasPrefix(tag, `"`) || !strings.HasSuffix(tag, `"`) {
		return nil, "", errors.New("priming GET must return a valid ETag for the conditional phase")
	}
	phases := []struct {
		name   string
		etag   string
		status int
	}{
		{"index_get", "", http.StatusOK},
		{"index_conditional_get", etag, http.StatusNotModified},
	}
	var results []result
	for _, phase := range phases {
		started := time.Now()
		samples, err := measure(ctx, cfg.Workers, cfg.Requests, func(ctx context.Context, _ int) (time.Duration, error) {
			start := time.Now()
			got, err := target.request(ctx, http.MethodGet, cfg.IndexPath, phase.etag, 0, nil, phase.status, nil)
			if err == nil && (phase.status == http.StatusOK || got != "") && got != etag {
				err = errors.New("index ETag changed during measurement")
			}
			return time.Since(start), err
		})
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", phase.name, err)
		}
		results = append(results, summarize(phase.name, phase.status, cfg.Requests, samples, time.Since(started)))
	}
	return results, etag, nil
}

func measure(ctx context.Context, workers, requests int,
	op func(context.Context, int) (time.Duration, error)) ([]time.Duration, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	samples := make([]time.Duration, requests)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(workers, requests) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= requests {
					return
				}
				elapsed, err := op(ctx, i)
				if err != nil {
					cancel(err)
					return
				}
				samples[i] = elapsed
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(samples, func(d time.Duration) bool { return d == 0 }), context.Cause(ctx)
}

type flightState struct {
	count int
	epoch int
}

func (start flightState) overlaps(end flightState) bool {
	return start.count > 0 && end.count > 0 && start.epoch == end.epoch
}

type flights struct {
	mu    sync.Mutex
	state flightState
}

func (f *flights) start() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.count++
}

func (f *flights) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.count--
	if f.state.count == 0 {
		f.state.epoch++
	}
}

func (f *flights) snapshot() flightState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func mixedUpload(ctx context.Context, target requester, cfg config) ([]result, string, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var runID [8]byte
	rand.Read(runID[:])
	prefix := "bench-" + hex.EncodeToString(runID[:])
	root := "/repository/" + cfg.Repo + "/" + prefix + "/"
	publish := func(ctx context.Context, class string, i int64, size int64) error {
		path := fmt.Sprintf("%s%s-%d.bin", root, class, i)
		data := randv2.NewChaCha8(sha256.Sum256([]byte(path)))
		_, err := target.request(ctx, http.MethodPut, path, "", size, io.LimitReader(data, size), http.StatusCreated, nil)
		return err
	}

	var active flights
	var wg, ready sync.WaitGroup
	var next atomic.Int64
	background := make([][]time.Duration, cfg.LargeWorkers)
	stop := make(chan struct{})
	ready.Add(cfg.LargeWorkers)
	backgroundStarted := time.Now()
	for worker := range cfg.LargeWorkers {
		wg.Go(func() {
			active.start()
			ready.Done()
			for {
				start := time.Now()
				err := publish(ctx, "large", next.Add(1), cfg.LargeBytes)
				active.end()
				if err != nil {
					cancel(fmt.Errorf("large upload: %w", err))
					return
				}
				background[worker] = append(background[worker], time.Since(start))
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				default:
					active.start()
				}
			}
		})
	}
	ready.Wait()
	started := time.Now()
	small, err := measure(ctx, cfg.Workers, cfg.Requests, func(ctx context.Context, i int) (time.Duration, error) {
		flight := active.snapshot()
		start := time.Now()
		err := publish(ctx, "small", int64(i), cfg.SmallBytes)
		elapsed := time.Since(start)
		if !flight.overlaps(active.snapshot()) {
			return 0, err
		}
		return elapsed, err
	})
	elapsed := time.Since(started)
	close(stop)
	wg.Wait()
	if err != nil {
		return nil, prefix, fmt.Errorf("small upload phase (prefix %s): %w", prefix, err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, prefix, fmt.Errorf("mixed upload (prefix %s): %w", prefix, err)
	}
	if len(small) == 0 {
		return nil, prefix, fmt.Errorf("no small uploads overlapped continuously with large uploads (prefix %s)", prefix)
	}
	large := slices.Concat(background...)
	return []result{
		summarize("small_upload_during_large_upload", http.StatusCreated, cfg.Requests, small, elapsed),
		summarize("large_upload", http.StatusCreated, len(large), large, time.Since(backgroundStarted)),
	}, prefix, nil
}
