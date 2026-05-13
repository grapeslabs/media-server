package archivestorage

import "sync"

var (
	DefaultResolver = NewResolver(NewLocalBackend())

	defaultResolverMu sync.RWMutex
)

// DefaultResolverSnapshot returns the current default resolver for read-only use.
func DefaultResolverSnapshot() *Resolver {
	defaultResolverMu.RLock()
	resolver := DefaultResolver
	defaultResolverMu.RUnlock()
	return resolver
}

// SetDefaultResolver updates the default resolver for future reads.
func SetDefaultResolver(resolver *Resolver) {
	defaultResolverMu.Lock()
	DefaultResolver = resolver
	defaultResolverMu.Unlock()
}
