package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/security"
)

func verifyCaptchaToken(ctx context.Context, token, remoteIP string) (bool, error) {
	if strings.TrimSpace(token) == "" {
		return false, nil
	}
	if strings.TrimSpace(cfg.CaptchaSecret) == "" {
		return false, fmt.Errorf("captcha verification is not configured")
	}
	form := url.Values{}
	form.Set("secret", cfg.CaptchaSecret)
	form.Set("response", token)
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.CaptchaVerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := secureHTTPClient
	if client == nil {
		client = security.NewPinnedHTTPClient(3*time.Second, cfg.TLSPinnedSPKI)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var body struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return false, err
	}
	return body.Success, nil
}
