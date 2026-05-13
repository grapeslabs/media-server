package archiveindex

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireReleaseReferenceCounting(t *testing.T) {
	outputDir := t.TempDir()

	storeA, err := Acquire(outputDir)
	if err != nil {
		t.Fatalf("Acquire(first) failed: %v", err)
	}
	storeB, err := Acquire(filepath.Join(outputDir, "."))
	if err != nil {
		t.Fatalf("Acquire(second) failed: %v", err)
	}
	if storeA != storeB {
		t.Fatal("Acquire must return the same store instance for normalized output_dir")
	}

	if err := Release(outputDir); err != nil {
		t.Fatalf("Release(first) failed: %v", err)
	}

	segmentID, err := storeA.InsertSegmentLocal(nil, SegmentInsert{
		StartTime:    time.Date(2026, 4, 7, 16, 0, 0, 0, time.UTC),
		EndTime:      time.Date(2026, 4, 7, 16, 0, 2, 0, time.UTC),
		DurationMS:   2000,
		RelativePath: "2026/04/07/16/segment_1.ts",
		StorageState: storageStateLocal,
	})
	if err != nil {
		t.Fatalf("store must stay open while refs > 0, insert failed: %v", err)
	}
	var localRows int
	if err := storeA.db.QueryRow(
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		LocalBackendName,
	).Scan(&localRows); err != nil {
		t.Fatalf("query local storage object failed: %v", err)
	}
	if localRows != 1 {
		t.Fatalf("expected one _local storage row, got %d", localRows)
	}

	if err := Release(filepath.Join(outputDir, ".")); err != nil {
		t.Fatalf("Release(second) failed: %v", err)
	}

	_, err = storeA.InsertSegmentLocal(nil, SegmentInsert{
		StartTime:    time.Date(2026, 4, 7, 16, 0, 3, 0, time.UTC),
		EndTime:      time.Date(2026, 4, 7, 16, 0, 5, 0, time.UTC),
		DurationMS:   2000,
		RelativePath: "2026/04/07/16/segment_2.ts",
		StorageState: storageStateLocal,
	})
	if err == nil {
		t.Fatal("expected insert to fail after final Release closes store")
	}

	storeC, err := Acquire(outputDir)
	if err != nil {
		t.Fatalf("Acquire(after close) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = Release(outputDir)
	})

	items, err := storeC.QuerySegmentsOverlap(nil, time.Date(2026, 4, 7, 15, 59, 0, 0, time.UTC), time.Date(2026, 4, 7, 16, 1, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("QuerySegmentsOverlap() failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected persisted segment count=1, got %d", len(items))
	}
}

func TestAcquireAndReleaseRejectEmptyOutputDir(t *testing.T) {
	if _, err := Acquire("   "); err == nil {
		t.Fatal("Acquire must reject empty output dir")
	}
	if err := Release("   "); err == nil {
		t.Fatal("Release must reject empty output dir")
	}
}

func TestAcquireSerializesConcurrentOpen(t *testing.T) {
	outputDir := t.TempDir()

	registryMu.Lock()
	registry = make(map[string]*registryEntry)
	registryMu.Unlock()

	originalOpen := openStore
	defer func() {
		openStore = originalOpen
		registryMu.Lock()
		registry = make(map[string]*registryEntry)
		registryMu.Unlock()
	}()

	var openCalls int32
	openStore = func(dir string) (*Store, error) {
		atomic.AddInt32(&openCalls, 1)
		time.Sleep(20 * time.Millisecond)
		return &Store{outputDir: dir}, nil
	}

	const workers = 8
	var wg sync.WaitGroup
	results := make(chan *Store, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store, err := Acquire(outputDir)
			if err != nil {
				errs <- err
				return
			}
			results <- store
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("Acquire() failed: %v", err)
	}

	var first *Store
	for store := range results {
		if first == nil {
			first = store
			continue
		}
		if store != first {
			t.Fatal("concurrent Acquire calls must return the same store instance")
		}
	}
	if got := atomic.LoadInt32(&openCalls); got != 1 {
		t.Fatalf("Open must be called once, got %d", got)
	}

	for i := 0; i < workers; i++ {
		if err := Release(outputDir); err != nil {
			t.Fatalf("Release(%d) failed: %v", i, err)
		}
	}
}
