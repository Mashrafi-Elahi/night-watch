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
	"sync"
	"time"
)

// Models returns the model ids to try, in order.
func Models() []string {
	if m := os.Getenv("GEMINI_MODEL"); m != "" {
		return strings.Split(m, ",")
	}
	return []string{"gemini-3.5-flash", "gemini-flash-latest", "gemini-3.5-flash-lite", "gemini-3.1-flash-lite"}
}

// HedgeAfter is how long to wait on one model before racing the next one.
var HedgeAfter = 4200 * time.Millisecond

var (
	badMu sync.Mutex
	bad   = map[string]time.Time{} // model|key -> skip until
)

// JSON races the models: the next one starts when the previous errors or is
// slower than HedgeAfter. The first success wins.
func JSON(ctx context.Context, system, user string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type res struct {
		out string
		err error
	}
	type combo struct{ model, key string }
	var models, skipped []combo
	now := time.Now()
	badMu.Lock()
	for _, m := range Models() {
		for _, k := range Keys() {
			if now.Before(bad[m+"|"+k]) {
				skipped = append(skipped, combo{m, k})
			} else {
				models = append(models, combo{m, k})
			}
		}
	}
	badMu.Unlock()
	models = append(models, skipped...) // recently failed pairs go last
	if len(models) == 0 {
		return "", errors.New("no GEMINI_API_KEY")
	}
	ch := make(chan res, len(models))
	started, finished := 0, 0
	var last error
	start := func() {
		m, key := models[started].model, models[started].key
		started++
		go func() {
			t0 := time.Now()
			out, err := call(ctx, m, key, system, user)
			if os.Getenv("LLM_DEBUG") != "" {
				fmt.Fprintf(os.Stderr, "llm %s %v err=%.120v\n", m, time.Since(t0).Round(time.Millisecond), err)
			}
			if err != nil {
				err = fmt.Errorf("%s: %w", m, err)
				if strings.Contains(err.Error(), " 429") || strings.Contains(err.Error(), " 404") {
					badMu.Lock()
					bad[m+"|"+key] = time.Now().Add(60 * time.Second)
					badMu.Unlock()
				}
			}
			ch <- res{out, err}
		}()
	}
	start()
	for finished < started {
		var hedge <-chan time.Time
		if started < len(models) {
			hedge = time.After(HedgeAfter)
		}
		select {
		case r := <-ch:
			finished++
			if r.err == nil {
				return r.out, nil
			}
			last = r.err
			if started < len(models) {
				start()
			}
		case <-hedge:
			start()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", last
}

// Available reports whether an API key is configured.
func Available() bool { return len(Keys()) > 0 }

var client = &http.Client{}

// Keys returns the API keys to rotate over (GEMINI_API_KEY, GEMINI_API_KEY_2, comma lists allowed).
func Keys() []string {
	var out []string
	for _, v := range []string{os.Getenv("GEMINI_API_KEY"), os.Getenv("GEMINI_API_KEY_2")} {
		for _, k := range strings.Split(v, ",") {
			if k = strings.TrimSpace(k); k != "" {
				out = append(out, k)
			}
		}
	}
	return out
}

func call(ctx context.Context, model, key, system, user string) (string, error) {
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
