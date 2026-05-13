package main

import (
	"sync"
	"sync/atomic"
	"time"
)

// Stats tracks process-wide counters for observability.
// Counters are atomic to keep the hot path lock-free.
type Stats struct {
	startedAt        time.Time
	totalRequests    atomic.Uint64
	successRequests  atomic.Uint64
	failedRequests   atomic.Uint64
	bytesTransferred atomic.Uint64
	activeDownloads  atomic.Int64

	mu          sync.Mutex
	recentMu    sync.RWMutex
	recent      []RecentDownload
	recentCap   int
}

type RecentDownload struct {
	Timestamp time.Time `json:"timestamp"`
	// URL is recorded for internal use (error logs) but not exposed in stats
	// to avoid leaking client download history via /api/stats.
	URL       string  `json:"-"`
	Host      string  `json:"host"`
	Bytes     int64   `json:"bytes"`
	Status    int     `json:"status"`
	DurationS float64 `json:"duration_seconds"`
}

func NewStats() *Stats {
	return &Stats{
		startedAt: time.Now(),
		recentCap: 50,
	}
}

func (s *Stats) StartRequest()  { s.totalRequests.Add(1); s.activeDownloads.Add(1) }
func (s *Stats) EndRequest(ok bool, n int64) {
	s.activeDownloads.Add(-1)
	s.bytesTransferred.Add(uint64(n))
	if ok {
		s.successRequests.Add(1)
	} else {
		s.failedRequests.Add(1)
	}
}

func (s *Stats) RecordRecent(r RecentDownload) {
	s.recentMu.Lock()
	defer s.recentMu.Unlock()
	s.recent = append(s.recent, r)
	if len(s.recent) > s.recentCap {
		s.recent = s.recent[len(s.recent)-s.recentCap:]
	}
}

func (s *Stats) Snapshot() map[string]any {
	s.recentMu.RLock()
	recent := make([]RecentDownload, len(s.recent))
	copy(recent, s.recent)
	s.recentMu.RUnlock()
	// Reverse so newest is first.
	for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
		recent[i], recent[j] = recent[j], recent[i]
	}
	return map[string]any{
		"uptime_seconds":    int64(time.Since(s.startedAt).Seconds()),
		"started_at":        s.startedAt.UTC().Format(time.RFC3339),
		"total_requests":    s.totalRequests.Load(),
		"success_requests":  s.successRequests.Load(),
		"failed_requests":   s.failedRequests.Load(),
		"bytes_transferred": s.bytesTransferred.Load(),
		"active_downloads":  s.activeDownloads.Load(),
		"recent":            recent,
	}
}
