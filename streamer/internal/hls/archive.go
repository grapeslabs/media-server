package hls

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

type ArchiveEntry struct {
	Duration      float64
	Filename      string
	Discontinuity bool
}

const (
	archiveVersion = 1
	headerSize     = 8 // Version(4) + Count(4)
)

// AppendHourArchive appends a single entry to the archive file.
// If the file does not exist, it creates it with a header.
// If it exists, it increments the count in the header and appends the entry.
func AppendHourArchive(dir string, entry ArchiveEntry) error {
	path := filepath.Join(dir, "archive.bin")

	// Open for Read/Write. Create if not exists.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
	if err != nil {
		return fmt.Errorf("open archive.bin: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat archive.bin: %w", err)
	}

	var count uint32

	if info.Size() == 0 {
		// New file: Write Header
		if err := binary.Write(f, binary.LittleEndian, uint32(archiveVersion)); err != nil {
			return fmt.Errorf("write version: %w", err)
		}
		// Count starts at 0, will be incremented to 1
		if err := binary.Write(f, binary.LittleEndian, uint32(0)); err != nil {
			return fmt.Errorf("write count: %w", err)
		}
	} else {
		// Existing file: Validate Version and Read Count
		if _, err := f.Seek(0, 0); err != nil {
			return fmt.Errorf("seek start: %w", err)
		}

		var ver uint32
		if err := binary.Read(f, binary.LittleEndian, &ver); err != nil {
			return fmt.Errorf("read version: %w", err)
		}
		if ver != archiveVersion {
			return fmt.Errorf("unsupported archive version: %d", ver)
		}

		if err := binary.Read(f, binary.LittleEndian, &count); err != nil {
			return fmt.Errorf("read count: %w", err)
		}
	}

	// Move to end to append new entry
	if _, err := f.Seek(0, 2); err != nil {
		return fmt.Errorf("seek end: %w", err)
	}

	var disc byte
	if entry.Discontinuity {
		disc = 1
	}
	if _, err := f.Write([]byte{disc}); err != nil {
		return fmt.Errorf("write disc: %w", err)
	}
	if err := binary.Write(f, binary.LittleEndian, entry.Duration); err != nil {
		return fmt.Errorf("write duration: %w", err)
	}
	fn := []byte(entry.Filename)
	if err := binary.Write(f, binary.LittleEndian, uint16(len(fn))); err != nil {
		return fmt.Errorf("write filename len: %w", err)
	}
	if _, err := f.Write(fn); err != nil {
		return fmt.Errorf("write filename: %w", err)
	}

	// Update Count at offset 4
	if _, err := f.Seek(4, 0); err != nil {
		return fmt.Errorf("seek count offset: %w", err)
	}
	count++
	if err := binary.Write(f, binary.LittleEndian, count); err != nil {
		return fmt.Errorf("update count: %w", err)
	}

	return nil
}

// WriteHourArchive overwrites the entire archive (legacy/compat)
func WriteHourArchive(dir string, entries []ArchiveEntry) error {
	path := filepath.Join(dir, "archive.bin")
	f, err := os.Create(path + tmpSuffix)
	if err != nil {
		return fmt.Errorf("create tmp archive.bin: %w", err)
	}
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(f.Name())
		}
	}()

	if err = binary.Write(f, binary.LittleEndian, uint32(archiveVersion)); err != nil {
		return err
	}
	if err = binary.Write(f, binary.LittleEndian, uint32(len(entries))); err != nil {
		return err
	}
	for _, e := range entries {
		var disc byte
		if e.Discontinuity {
			disc = 1
		}
		if _, err = f.Write([]byte{disc}); err != nil {
			return err
		}
		if err = binary.Write(f, binary.LittleEndian, e.Duration); err != nil {
			return err
		}
		fn := []byte(e.Filename)
		if err = binary.Write(f, binary.LittleEndian, uint16(len(fn))); err != nil {
			return err
		}
		if _, err = f.Write(fn); err != nil {
			return err
		}
	}

	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(path+tmpSuffix, path); err != nil {
		return err
	}
	return nil
}

func LoadHourArchive(dir string) ([]ArchiveEntry, error) {
	path := filepath.Join(dir, "archive.bin")
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var version uint32
	if err = binary.Read(f, binary.LittleEndian, &version); err != nil {
		return nil, err
	}
	if version != archiveVersion {
		return nil, fmt.Errorf("unsupported version %d", version)
	}

	var num uint32
	if err = binary.Read(f, binary.LittleEndian, &num); err != nil {
		return nil, err
	}

	entries := make([]ArchiveEntry, num)
	for i := uint32(0); i < num; i++ {
		var disc byte
		if err = binary.Read(f, binary.LittleEndian, &disc); err != nil {
			return nil, err
		}
		entries[i].Discontinuity = disc == 1

		if err = binary.Read(f, binary.LittleEndian, &entries[i].Duration); err != nil {
			return nil, err
		}

		var fnLen uint16
		if err = binary.Read(f, binary.LittleEndian, &fnLen); err != nil {
			return nil, err
		}
		fn := make([]byte, fnLen)
		if _, err = f.Read(fn); err != nil {
			return nil, err
		}
		entries[i].Filename = string(fn)
	}
	return entries, nil
}
