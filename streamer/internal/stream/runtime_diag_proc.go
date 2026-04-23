package stream

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func readProcKeyValueMap(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		out[key] = val
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseKBField(raw string) int64 {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func parseIntField(raw string) int {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0
	}
	return v
}

func parseInt64Field(raw string) int64 {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

type procIOMetrics struct {
	readBytes           int64
	writeBytes          int64
	cancelledWriteBytes int64
}

func readProcIOMetrics() procIOMetrics {
	m, err := readProcKeyValueMap("/proc/self/io")
	if err != nil {
		return procIOMetrics{}
	}
	return parseProcIOMetrics(m)
}

func parseProcIOMetrics(m map[string]string) procIOMetrics {
	if len(m) == 0 {
		return procIOMetrics{}
	}
	return procIOMetrics{
		readBytes:           parseInt64Field(m["read_bytes"]),
		writeBytes:          parseInt64Field(m["write_bytes"]),
		cancelledWriteBytes: parseInt64Field(m["cancelled_write_bytes"]),
	}
}

func countOpenFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0
	}
	return len(entries)
}

func readCgroupMemoryStatsKB() (currentKB, anonKB, fileKB, shmemKB, slabKB int64) {
	cgPath := readSelfCgroupPath()
	if cgPath == "" {
		return 0, 0, 0, 0, 0
	}

	memCurrentPath := "/sys/fs/cgroup" + cgPath + "/memory.current"
	memStatPath := "/sys/fs/cgroup" + cgPath + "/memory.stat"

	if b, err := os.ReadFile(memCurrentPath); err == nil {
		if v, errParse := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); errParse == nil {
			currentKB = v / 1024
		}
	}

	if m, err := readProcSpaceKVMap(memStatPath); err == nil {
		anonKB = m["anon"] / 1024
		fileKB = m["file"] / 1024
		shmemKB = m["shmem"] / 1024
		slabKB = m["slab"] / 1024
	}

	return currentKB, anonKB, fileKB, shmemKB, slabKB
}

func readSelfCgroupPath() string {
	f, err := os.Open("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		// cgroup v2 unified hierarchy
		if parts[0] == "0" {
			p := strings.TrimSpace(parts[2])
			if p == "" || p == "/" {
				return ""
			}
			return p
		}
	}
	return ""
}

func readProcSpaceKVMap(path string) (map[string]int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]int64)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		out[fields[0]] = v
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
