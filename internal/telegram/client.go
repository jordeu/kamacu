// Package telegram connects one private Telegram chat to the published inbox.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"
)

type client struct {
	http  *http.Client
	base  string
	token string
}

var tokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

type apiError struct {
	code  int
	retry time.Duration
}

func (e *apiError) Error() string {
	switch e.code {
	case 401, 404:
		return "Telegram rejected the token. Disconnect and configure the bot again."
	case 403:
		return "Telegram denied access. Check whether the bot is blocked."
	case 409:
		return "Another receiver is using this bot. Use a dedicated bot without a webhook."
	case 429:
		return "Telegram requested a delay. Kamacu will retry."
	default:
		return fmt.Sprintf("Telegram returned error %d.", e.code)
	}
}

// The URL contains the credential. Never propagate a transport error or response body.
func (c client) call(ctx context.Context, method string, params any, result any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(data))
	if err != nil {
		return errors.New("Invalid Telegram request.")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("Could not reach Telegram.")
	}
	defer resp.Body.Close()
	var envelope struct {
		OK         bool            `json:"ok"`
		ErrorCode  int             `json:"error_code"`
		Result     json.RawMessage `json:"result"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&envelope)
	if resp.StatusCode != http.StatusOK {
		return &apiError{resp.StatusCode, time.Duration(envelope.Parameters.RetryAfter) * time.Second}
	}
	if err != nil {
		return errors.New("Invalid response from Telegram.")
	}
	if !envelope.OK {
		return &apiError{envelope.ErrorCode, time.Duration(envelope.Parameters.RetryAfter) * time.Second}
	}
	if result != nil {
		if err := json.Unmarshal(envelope.Result, result); err != nil {
			return errors.New("Invalid result from Telegram.")
		}
	}
	return nil
}

type user struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Bot      bool   `json:"is_bot"`
}
type message struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	From  user   `json:"from"`
	Text  string `json:"text"`
	Reply *struct {
		ID int64 `json:"message_id"`
	} `json:"reply_to_message"`
}
type update struct {
	ID       int64    `json:"update_id"`
	Message  *message `json:"message"`
	Callback *struct {
		ID      string   `json:"id"`
		From    user     `json:"from"`
		Message *message `json:"message"`
		Data    string   `json:"data"`
	} `json:"callback_query"`
}
