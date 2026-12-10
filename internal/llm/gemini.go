// Package llm calls the Gemini API. Used only at rule compile time.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// Models returns the model ids to try, in order.
func Models() []string {
	if m := os.Getenv("GEMINI_MODEL"); m != "" {
		return strings.Split(m, ",")
	}
	return []string{"gemini-3.5-flash", "gemini-flash-latest", "gemini-3.5-flash-lite", "gemini-3.1-flash-lite"}
}

// JSON tries each model in turn until one answers.
func JSON(ctx context.Context, system, user string) (string, error) {
	var last error
	for _, m := range Models() {
		if ctx.Err() != nil {
			break
		}
		out, err := call(ctx, m, system, user)
		if err == nil {
			return out, nil
		}
		last = err
	}
	if last == nil {
		last = ctx.Err()
	}
	return "", last
}

// Available reports whether an API key is configured.
func Available() bool { return os.Getenv("GEMINI_API_KEY") != "" }

var client = &http.Client{}

func call(ctx context.Context, model, system, user string) (string, error) {
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		return "", errors.New("no GEMINI_API_KEY")
	}
	gen := map[string]any{"temperature": 0, "responseMimeType": "application/json"}
	if strings.HasPrefix(model, "gemini-2.5") {
		gen["thinkingConfig"] = map[string]any{"thinkingBudget": 0}
	} else if lvl := os.Getenv("GEMINI_THINKING"); lvl != "none" {
		if lvl == "" {
			lvl = "low"
		}
		gen["thinkingConfig"] = map[string]any{"thinkingLevel": lvl}
	}
	body, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": []any{map[string]string{"text": system}}},
		"contents":          []any{map[string]any{"role": "user", "parts": []any{map[string]string{"text": user}}}},
		"generationConfig":  gen,
	})
	url := "https://generativelanguage.googleapis.com/v1beta/models/" + model + ":generateContent"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", key)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("gemini %d: %.300s", resp.StatusCode, raw)
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, c := range out.Candidates {
		for _, p := range c.Content.Parts {
			if !p.Thought {
				sb.WriteString(p.Text)
			}
		}
		break
	}
	if sb.Len() == 0 {
		return "", errors.New("gemini: empty response")
	}
	return sb.String(), nil
}
