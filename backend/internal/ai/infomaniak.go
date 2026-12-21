package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
)

// Part is one part of what is asked: text, or a picture (ImageURL is a data: URL).
type Part struct {
	Text     string
	ImageURL string
}

// MarshalJSON writes the part as the service takes it.
func (p Part) MarshalJSON() ([]byte, error) {
	if p.ImageURL != "" {
		return json.Marshal(struct {
			Type     string            `json:"type"`
			ImageURL map[string]string `json:"image_url"`
		}{"image_url", map[string]string{"url": p.ImageURL}})
	}
	return json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"text", p.Text})
}

// Answer is what the service said: the text, and the tokens it reported (nil: none).
type Answer struct {
	Text   string
	Tokens *int64
}

// Completer asks the service one question (AiClient.complete). Its failure is ErrFailed.
type Completer interface {
	Complete(ctx context.Context, content []Part) (Answer, error)
}

// CompleterFunc is a Completer made of a function.
type CompleterFunc func(ctx context.Context, content []Part) (Answer, error)

// Complete calls f.
func (f CompleterFunc) Complete(ctx context.Context, content []Part) (Answer, error) {
	return f(ctx, content)
}

// Infomaniak is the service itself.
type Infomaniak struct {
	Settings Settings
	// BaseURL replaces the service's address (tests); empty: the real one, which has the product ID in it.
	BaseURL string
	// HTTP is the client (nil: one with Timeout)
	HTTP *http.Client
	// Log is where failures go (nil: the default logger). Neither the address (the product ID), the token nor an
	// error's body ever go into it.
	Log *slog.Logger
}

func (c *Infomaniak) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// maxAnswer is how much of an answer is read.
const maxAnswer = 32 << 20

// Complete sends the question and returns the answer's first choice.
func (c *Infomaniak) Complete(ctx context.Context, content []Part) (Answer, error) {
	base := c.BaseURL
	if base == "" {
		base = "https://api.infomaniak.com/2/ai/" + c.Settings.ProductID + "/openai/v1"
	}
	body, err := json.Marshal(map[string]any{
		"model": c.Settings.Model, "temperature": 0,
		"messages": []any{map[string]any{"role": "user", "content": content}},
	})
	if err != nil {
		return Answer{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+Endpoint, bytes.NewReader(body))
	if err != nil {
		c.log().Warn("AI service " + Endpoint + " not reachable: request")
		return Answer{}, ErrFailed
	}
	request.Header.Set("Authorization", "Bearer "+c.Settings.Token)
	request.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: Timeout}
	}
	response, err := client.Do(request)
	if err != nil {
		// The error's text has the address in it: only its kind is logged
		kind := "URLError"
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			kind = "TimeoutError"
		}
		c.log().Warn("AI service " + Endpoint + " not reachable: " + kind)
		return Answer{}, ErrFailed
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		c.log().Warn(fmt.Sprintf("AI service %s answered HTTP %d", Endpoint, response.StatusCode))
		return Answer{}, ErrFailed
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		c.log().Warn("AI service " + Endpoint + " not reachable: OSError")
		return Answer{}, ErrFailed
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Total json.Number `json:"total_tokens"`
		} `json:"usage"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&answer); err != nil || len(answer.Choices) == 0 {
		c.log().Warn("AI service " + Endpoint + " sent an unexpected answer")
		return Answer{}, ErrFailed
	}
	out := Answer{Text: pyStr(answer.Choices[0].Message.Content)}
	if n, err := answer.Usage.Total.Int64(); err == nil && answer.Usage.Total != "" {
		out.Tokens = &n
	}
	return out, nil
}
