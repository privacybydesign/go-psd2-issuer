package main

import (
	"context"
	"errors"
	"log/slog"
	"psd2-issuer/enablenow"
	"sync"
	"time"
)

// providerCache remembers the banks enablenow knows, to show their names and
// logos. This is not user data: it is the same list for everyone.
type providerCache struct {
	mutex     sync.Mutex
	providers []enablenow.Provider
	fetchedAt time.Time
}

const providerCacheTTL = time.Hour

// providerRetryInterval is how long a failed fetch is not retried, so a
// broken list does not cost a call on every request.
const providerRetryInterval = time.Minute

// list returns the banks in the order enablenow gives them. When refreshing
// fails, the previous list is used for as long as there is one.
func (c *providerCache) list(ctx context.Context, client enablenow.Client) ([]enablenow.Provider, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if time.Since(c.fetchedAt) > providerCacheTTL || (c.providers == nil && time.Since(c.fetchedAt) > providerRetryInterval) {
		providers, err := client.ListProviders(ctx)
		c.fetchedAt = time.Now()
		if err != nil {
			slog.Warn("failed to list enablenow providers", "error", err)
			if c.providers == nil {
				return nil, err
			}
		} else {
			c.providers = providers
		}
	}
	if c.providers == nil {
		return nil, errors.New("the list of banks is not available")
	}
	return c.providers, nil
}

// get returns the provider with the given key. Failing to load the list is
// not an error for the caller: the bank is then shown by its key.
func (c *providerCache) get(ctx context.Context, client enablenow.Client, key string) (enablenow.Provider, bool) {
	if key == "" {
		return enablenow.Provider{}, false
	}
	providers, err := c.list(ctx, client)
	if err != nil {
		return enablenow.Provider{}, false
	}
	for _, p := range providers {
		if p.ProviderKey == key {
			return p, true
		}
	}
	return enablenow.Provider{}, false
}
