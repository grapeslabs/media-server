package hlsarchive

import (
	"sync"

	"videostream/internal/archivestorage"
)

var (
	storageResolverMu sync.RWMutex
	storageResolver   *archivestorage.Resolver
)

func SetStorageResolver(resolver *archivestorage.Resolver) {
	storageResolverMu.Lock()
	storageResolver = resolver
	storageResolverMu.Unlock()
}

func activeStorageResolver() *archivestorage.Resolver {
	storageResolverMu.RLock()
	resolver := storageResolver
	storageResolverMu.RUnlock()
	if resolver != nil {
		return resolver
	}
	return archivestorage.DefaultResolverSnapshot()
}
