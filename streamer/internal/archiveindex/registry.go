package archiveindex

import "sync"

type registryEntry struct {
	store *Store
	refs  int
}

var (
	registryMu sync.Mutex
	registry   = make(map[string]*registryEntry)
)

func Acquire(outputDir string) (*Store, error) {
	normalized, err := normalizeOutputDir(outputDir)
	if err != nil {
		return nil, err
	}

	registryMu.Lock()
	if entry, ok := registry[normalized]; ok {
		entry.refs++
		store := entry.store
		registryMu.Unlock()
		return store, nil
	}
	registryMu.Unlock()

	opened, err := Open(normalized)
	if err != nil {
		return nil, err
	}

	registryMu.Lock()
	if entry, ok := registry[normalized]; ok {
		entry.refs++
		store := entry.store
		registryMu.Unlock()
		_ = opened.Close()
		return store, nil
	}
	registry[normalized] = &registryEntry{store: opened, refs: 1}
	registryMu.Unlock()
	return opened, nil
}

func Release(outputDir string) error {
	normalized, err := normalizeOutputDir(outputDir)
	if err != nil {
		return err
	}

	registryMu.Lock()
	entry, ok := registry[normalized]
	if !ok {
		registryMu.Unlock()
		return nil
	}
	entry.refs--
	if entry.refs > 0 {
		registryMu.Unlock()
		return nil
	}
	delete(registry, normalized)
	store := entry.store
	registryMu.Unlock()
	return store.Close()
}
