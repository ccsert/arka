package observability

import (
	"context"
	"fmt"
	"os"
	"runtime/metrics"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func (m *Metrics) SetJobQueueScraper(fn func(context.Context) (queued, running int64, err error)) {
	m.mu.Lock()
	m.jobQueueFn = fn
	m.mu.Unlock()
}

func (m *Metrics) ObserveJobAttempt(kind domain.AsyncJobKind, err error, dur time.Duration) {
	if m == nil {
		return
	}
	outcome := "success"
	if err != nil {
		outcome = "error"
	}
	key := fmt.Sprintf(`kind="%s",outcome="%s"`, escapeLabel(string(kind)), outcome)
	m.mu.Lock()
	h := m.jobDurations[key]
	if h == nil {
		h = newHistogram()
		m.jobDurations[key] = h
	}
	h.observe(dur.Seconds())
	m.mu.Unlock()
}

func writeRuntimeMetrics(b *strings.Builder) {
	samples := []metrics.Sample{
		{Name: "/sched/goroutines:goroutines"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples)
	fmt.Fprintf(b, "# HELP go_goroutines Current number of goroutines.\n# TYPE go_goroutines gauge\ngo_goroutines %d\n", samples[0].Value.Uint64())
	fmt.Fprintf(b, "# HELP go_memstats_heap_alloc_bytes Current bytes allocated for heap objects.\n# TYPE go_memstats_heap_alloc_bytes gauge\ngo_memstats_heap_alloc_bytes %d\n", samples[1].Value.Uint64())
	fmt.Fprintf(b, "# HELP go_gc_cycles_total Number of completed Go GC cycles.\n# TYPE go_gc_cycles_total counter\ngo_gc_cycles_total %d\n", samples[2].Value.Uint64())

	// Linux exposes the process resident set as the second field in statm, in pages.
	fmt.Fprintln(b, "# HELP process_resident_memory_bytes Resident set size in bytes, available on Linux.")
	fmt.Fprintln(b, "# TYPE process_resident_memory_bytes gauge")
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) > 1 {
			if pages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				fmt.Fprintf(b, "process_resident_memory_bytes %d\n", pages*uint64(os.Getpagesize()))
			}
		}
	}
}
