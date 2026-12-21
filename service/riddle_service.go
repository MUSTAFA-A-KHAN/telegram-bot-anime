package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	// RiddleSystemPrompt must match the system prompt used during fine-tuning.
	RiddleSystemPrompt = "Generate a short, clever 2-4 line rhyming riddle for the given word. Never include the word itself."

	defaultRiddleLLMURL   = "http://127.0.0.1:8080/v1"
	defaultRiddleLLMModel = "riddle-qwen3-0.6b"
	maskedWord            = "******"
)

var thinkTagRe = regexp.MustCompile(`(?is)<think>.*?</think>`)

// RiddleCacheStore abstracts persistent caching (implemented by repository.RiddleCache).
type RiddleCacheStore interface {
	Get(ctx context.Context, word string) (riddle string, hit bool, err error)
	Save(ctx context.Context, word, riddle, model string) error
}

// RiddleResult contains the returned riddle and whether it came from cache.
type RiddleResult struct {
	Riddle    string
	FromCache bool
}

// RiddleService generates riddles using a keep-alive HTTP connection to llama-server or Ollama
// and caches results in MongoDB for instant repeat replies.
type RiddleService struct {
	baseURL    string
	model      string
	apiKey     string
	httpClient *http.Client
	cache      RiddleCacheStore
}

// NewRiddleService creates a RiddleService configured via RIDDLE_LLM_URL, RIDDLE_LLM_MODEL,
// and optional RIDDLE_LLM_API_KEY environment variables.
func NewRiddleService(cache RiddleCacheStore) *RiddleService {
	baseURL := strings.TrimSpace(os.Getenv("RIDDLE_LLM_URL"))
	if baseURL == "" {
		baseURL = defaultRiddleLLMURL
	}
	model := strings.TrimSpace(os.Getenv("RIDDLE_LLM_MODEL"))
	if model == "" {
		model = defaultRiddleLLMModel
	}
	return NewRiddleServiceWithConfig(baseURL, model, strings.TrimSpace(os.Getenv("RIDDLE_LLM_API_KEY")), cache)
}

// NewRiddleServiceWithConfig creates a RiddleService with explicit endpoint settings.
func NewRiddleServiceWithConfig(baseURL, model, apiKey string, cache RiddleCacheStore) *RiddleService {
	return &RiddleService{
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		cache: cache,
	}
}

// GetRiddle returns a cached riddle immediately when available; otherwise it calls the
// fine-tuned LLM over HTTP, enforces the no-leak rule (retry once, then mask), and caches the result.
func (s *RiddleService) GetRiddle(ctx context.Context, word string) (RiddleResult, error) {
	cleanWord := strings.TrimSpace(word)
	if cleanWord == "" {
		return RiddleResult{}, fmt.Errorf("word cannot be empty")
	}

	if s.cache != nil {
		cached, hit, err := s.cache.Get(ctx, cleanWord)
		if err != nil {
			log.Printf("riddle cache lookup failed for %q: %v", cleanWord, err)
		} else if hit {
			return RiddleResult{Riddle: cached, FromCache: true}, nil
		}
	}

	var riddle string
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		riddle, err = s.callLLM(ctx, cleanWord)
		if err != nil {
			return RiddleResult{}, err
		}
		if !containsTargetWord(riddle, cleanWord) {
			break
		}
	}

	// Never leak the answer word even if both model attempts slipped up.
	riddle = maskTargetWord(riddle, cleanWord)

	if s.cache != nil {
		if saveErr := s.cache.Save(ctx, cleanWord, riddle, s.model); saveErr != nil {
			log.Printf("riddle cache save failed for %q: %v", cleanWord, saveErr)
		}
	}

	return RiddleResult{Riddle: riddle, FromCache: false}, nil
}

type chatCompletionRequest struct {
	Model              string            `json:"model"`
	Temperature        float64           `json:"temperature"`
	TopP               float64           `json:"top_p"`
	MaxTokens          int               `json:"max_tokens"`
	ChatTemplateKwargs map[string]any    `json:"chat_template_kwargs,omitempty"`
	Messages           []chatMessageItem `json:"messages"`
}

type chatMessageItem struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (s *RiddleService) callLLM(ctx context.Context, word string) (string, error) {
	payload := chatCompletionRequest{
		Model:       s.model,
		Temperature: 0.6,
		TopP:        0.9,
		MaxTokens:   80,
		// Disable thinking tokens on Qwen3 models so replies stay fast and clean.
		ChatTemplateKwargs: map[string]any{"enable_thinking": false},
		Messages: []chatMessageItem{
			{Role: "system", Content: RiddleSystemPrompt},
			{Role: "user", Content: word},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("riddle llm returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var decoded chatCompletionResponse
	if err := json.Unmarshal(respBody, &decoded); err != nil {
		return "", fmt.Errorf("decode riddle response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return "", fmt.Errorf("riddle llm returned no choices")
	}

	return stripThinkTags(decoded.Choices[0].Message.Content), nil
}

func stripThinkTags(text string) string {
	return strings.TrimSpace(thinkTagRe.ReplaceAllString(text, ""))
}

func targetWordRegex(word string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(word) + `(?:s|es|'s)?\b`)
}

func containsTargetWord(riddle, word string) bool {
	return targetWordRegex(word).MatchString(riddle)
}

func maskTargetWord(riddle, word string) string {
	return targetWordRegex(word).ReplaceAllString(riddle, maskedWord)
}
