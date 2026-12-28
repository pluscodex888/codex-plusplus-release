package imageasset

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type eventRecord struct {
	TimestampMS int64  `json:"timestamp_ms"`
	Type        string `json:"type"`
	Files       int64  `json:"files"`
	Bytes       int64  `json:"bytes"`
	Status      int    `json:"status,omitempty"`
}

type StatsSummary struct {
	GeneratedFilesTotal int64 `json:"generated_files_total"`
	GeneratedBytesTotal int64 `json:"generated_bytes_total"`
	CleanedFilesTotal   int64 `json:"cleaned_files_total"`
	CleanedBytesTotal   int64 `json:"cleaned_bytes_total"`
	CurrentFiles        int64 `json:"current_files"`
	CurrentBytes        int64 `json:"current_bytes"`
	ExpiredPendingFiles int64 `json:"expired_pending_files"`
	ExpiredPendingBytes int64 `json:"expired_pending_bytes"`
	DownloadRequests    int64 `json:"download_requests_total"`
	DownloadedBytes     int64 `json:"downloaded_bytes_total"`
}

type StatsBucket struct {
	BucketStartMS    int64 `json:"bucket_start_ms"`
	GeneratedFiles   int64 `json:"generated_files"`
	DiskWriteBytes   int64 `json:"disk_write_bytes"`
	CleanedFiles     int64 `json:"cleaned_files"`
	CleanedBytes     int64 `json:"cleaned_bytes"`
	DownloadRequests int64 `json:"download_requests"`
	DownloadedBytes  int64 `json:"downloaded_bytes"`
}

type Stats struct {
	GeneratedAtMS int64         `json:"generated_at_ms"`
	FromMS        int64         `json:"from_ms"`
	ToMS          int64         `json:"to_ms"`
	Summary       StatsSummary  `json:"summary"`
	Timeline      []StatsBucket `json:"timeline"`
}

var eventWriteMu sync.Mutex

func recordEvent(config Config, event eventRecord) error {
	if config.StorageDir == "" || event.TimestampMS <= 0 {
		return nil
	}
	eventTime := time.UnixMilli(event.TimestampMS).UTC()
	dir := filepath.Join(config.StorageDir, "events", eventTime.Format("2006"), eventTime.Format("01"))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	eventWriteMu.Lock()
	defer eventWriteMu.Unlock()
	file, err := os.OpenFile(filepath.Join(dir, eventTime.Format("2006-01-02")+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func CollectStats(config Config, from, to, now time.Time) (Stats, error) {
	stats := Stats{GeneratedAtMS: now.UnixMilli(), FromMS: from.UnixMilli(), ToMS: to.UnixMilli()}
	if config.StorageDir == "" {
		return stats, errors.New("image delivery is not configured")
	}
	buckets := make(map[int64]*StatsBucket)
	eventsRoot := filepath.Join(config.StorageDir, "events")
	err := filepath.WalkDir(eventsRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		return readEventFile(path, func(event eventRecord) {
			applyTotalEvent(&stats.Summary, event)
			if event.TimestampMS < stats.FromMS || event.TimestampMS >= stats.ToMS {
				return
			}
			bucketMS := time.UnixMilli(event.TimestampMS).UTC().Truncate(time.Hour).UnixMilli()
			bucket := buckets[bucketMS]
			if bucket == nil {
				bucket = &StatsBucket{BucketStartMS: bucketMS}
				buckets[bucketMS] = bucket
			}
			applyBucketEvent(bucket, event)
		})
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return stats, err
	}
	if err = scanCurrentAssets(config, now, &stats.Summary); err != nil {
		return stats, err
	}
	keys := make([]int64, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	stats.Timeline = make([]StatsBucket, 0, len(keys))
	for _, key := range keys {
		stats.Timeline = append(stats.Timeline, *buckets[key])
	}
	return stats, nil
}

func readEventFile(path string, consume func(eventRecord)) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var event eventRecord
		if json.Unmarshal(scanner.Bytes(), &event) == nil {
			consume(event)
		}
	}
	return scanner.Err()
}

func applyTotalEvent(summary *StatsSummary, event eventRecord) {
	switch event.Type {
	case "generated":
		summary.GeneratedFilesTotal += event.Files
		summary.GeneratedBytesTotal += event.Bytes
	case "cleaned":
		summary.CleanedFilesTotal += event.Files
		summary.CleanedBytesTotal += event.Bytes
	case "download":
		summary.DownloadRequests += event.Files
		summary.DownloadedBytes += event.Bytes
	}
}

func applyBucketEvent(bucket *StatsBucket, event eventRecord) {
	switch event.Type {
	case "generated":
		bucket.GeneratedFiles += event.Files
		bucket.DiskWriteBytes += event.Bytes
	case "cleaned":
		bucket.CleanedFiles += event.Files
		bucket.CleanedBytes += event.Bytes
	case "download":
		bucket.DownloadRequests += event.Files
		bucket.DownloadedBytes += event.Bytes
	}
}

func scanCurrentAssets(config Config, now time.Time, summary *StatsSummary) error {
	metadataDir := filepath.Join(config.StorageDir, "metadata")
	entries, err := os.ReadDir(metadataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(metadataDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var meta metadata
		if json.Unmarshal(data, &meta) != nil {
			continue
		}
		path, pathErr := safeAssetPath(config, meta.RelativePath)
		if pathErr != nil {
			continue
		}
		if _, statErr := os.Stat(path); statErr != nil {
			continue
		}
		summary.CurrentFiles++
		summary.CurrentBytes += meta.SizeBytes
		if meta.ExpiresAt <= now.Unix() {
			summary.ExpiredPendingFiles++
			summary.ExpiredPendingBytes += meta.SizeBytes
		}
	}
	return nil
}
