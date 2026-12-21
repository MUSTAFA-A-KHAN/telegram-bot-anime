package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type memoryRiddleCache struct {
	data map[string]string
}

func newMemoryRiddleCache() *memoryRiddleCache {
	return &memoryRiddleCache{data: make(map[string]string)}
}

func (m *memoryRiddleCache) Get(_ context.Context, word string) (string, bool, error) {
	v, ok := m.data[strings.ToLower(strings.TrimSpace(word))]
	return v, ok, nil
}

func (m *memoryRiddleCache) Save(_ context.Context, word, riddle, _ string) error {
	m.data[strings.ToLower(strings.TrimSpace(word))] = riddle
	return nil
}

func TestRiddleService_CacheHitSkipsLLM(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	cache := newMemoryRiddleCache()
	cache.data["shadow"] = "I follow your steps in the sun."
	svc := NewRiddleServiceWithConfig(srv.URL, "riddle-qwen3-0.6b", "", cache)

	res, err := svc.GetRiddle(context.Background(), "Shadow")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.FromCache {
		t.Fatalf("expected cache hit")
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls on cache hit, got %d", calls.Load())
	}
}

func TestRiddleService_StripsThinkAndCaches(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "<think>plan rhyme</think>\nI mimic your moves all day,\nAt night I fade away."}},
			},
		})
	}))
	defer srv.Close()

	cache := newMemoryRiddleCache()
	svc := NewRiddleServiceWithConfig(srv.URL, "riddle-qwen3-0.6b", "", cache)

	res1, err := svc.GetRiddle(context.Background(), "Shadow")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res1.FromCache {
		t.Fatalf("expected cache miss on first call")
	}
	if strings.Contains(res1.Riddle, "<think>") {
		t.Fatalf("expected think tags stripped, got %q", res1.Riddle)
	}

	res2, err := svc.GetRiddle(context.Background(), "shadow")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res2.FromCache {
		t.Fatalf("expected cache hit on second call")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 total LLM call, got %d", calls.Load())
	}
}

func TestRiddleService_RetriesOnLeakAndMasksFallback(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "A shadow walks beside you.\nShadows vanish at noon."}},
			},
		})
	}))
	defer srv.Close()

	cache := newMemoryRiddleCache()
	svc := NewRiddleServiceWithConfig(srv.URL, "riddle-qwen3-0.6b", "", cache)

	res, err := svc.GetRiddle(context.Background(), "Shadow")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 LLM calls (1 retry on leak), got %d", calls.Load())
	}
	if containsTargetWord(res.Riddle, "Shadow") {
		t.Fatalf("expected target word to be masked, got %q", res.Riddle)
	}
	if !strings.Contains(res.Riddle, maskedWord) {
		t.Fatalf("expected mask %q in %q", maskedWord, res.Riddle)
	}
}
