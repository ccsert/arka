package s3

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

const credentialMargin = 30 * time.Second

type signingCredentials struct {
	cache   *aws.CredentialsCache
	sem     chan struct{}
	expires time.Time
}

func newSigningCredentials(cache *aws.CredentialsCache) *signingCredentials {
	return &signingCredentials{cache: cache, sem: make(chan struct{}, 1)}
}

func loadSigningCredentials(ctx context.Context, cfg Config) (*signingCredentials, error) {
	switch cfg.AuthMode {
	case "", "static":
		if cfg.AccessKey == "" || cfg.SecretKey == "" {
			return nil, errors.New("static S3 auth requires accessKey and secretKey")
		}
		return newSigningCredentials(aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""))), nil
	case "aws_default":
		if cfg.AccessKey != "" || cfg.SecretKey != "" {
			return nil, errors.New("aws_default cannot be combined with static S3 keys")
		}
		sdk, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Region))
		if err != nil {
			return nil, errors.New("cannot load AWS default credential chain")
		}
		cache, ok := sdk.Credentials.(*aws.CredentialsCache)
		if !ok {
			return nil, errors.New("AWS default credential cache unavailable")
		}
		return newSigningCredentials(cache), nil
	default:
		return nil, errors.New("unsupported S3 authMode")
	}
}

func (p *signingCredentials) snapshot(ctx context.Context) (aws.Credentials, error) {
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	case <-ctx.Done():
		return aws.Credentials{}, ctx.Err()
	}
	// IMDS can extend a cached credential when refreshing fails. Invalidate before
	// retrieval so only a newly issued credential can cross its expiry boundary.
	if !p.expires.IsZero() && time.Until(p.expires) < credentialMargin+time.Second {
		p.cache.Invalidate()
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return aws.Credentials{}, err
		}
		creds, err := p.cache.Retrieve(ctx)
		if err != nil || !creds.HasKeys() {
			return aws.Credentials{}, errors.New("S3 credentials unavailable")
		}
		p.expires = creds.Expires
		if !creds.CanExpire || time.Until(creds.Expires) >= credentialMargin+time.Second {
			return creds, nil
		}
		p.cache.Invalidate()
	}
	return aws.Credentials{}, errors.New("S3 credentials have insufficient remaining lifetime")
}

type signedTransport struct {
	store *Store
	next  http.RoundTripper
}

func (t signedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	creds, err := t.store.credentials.snapshot(req.Context())
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	signed := req.Clone(req.Context())
	t.store.signV4At(signed, req.Header.Get("X-Amz-Content-Sha256"), time.Now().UTC(), creds)
	return t.next.RoundTrip(signed)
}
