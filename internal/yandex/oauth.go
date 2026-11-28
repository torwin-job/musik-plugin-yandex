package yandex

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Public OAuth credentials of the official Yandex Music Android app.
// They ship inside a publicly downloadable APK; requests present as that app.
const (
	MusicClientID     = "23cabbbdc6cd418abb4b39c32c41195d"
	MusicClientSecret = "53bc75238f0c4d08a118e51fe9203300"
)

// DeviceCode is the pair shown to the user during the OAuth device flow.
type DeviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURL         string `json:"verification_url"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
	VerificationURLComplete string `json:"verification_url_complete,omitempty"`
}

// RequestDeviceCode starts the OAuth device flow.
func (c *Client) RequestDeviceCode(ctx context.Context, deviceName string) (DeviceCode, error) {
	if deviceName == "" {
		deviceName = "musik"
	}
	form := url.Values{
		"client_id":   {MusicClientID},
		"device_id":   {randomDeviceID()},
		"device_name": {deviceName},
	}
	raw, err := c.oauthForm(ctx, "/device/code", form)
	if err != nil {
		return DeviceCode{}, err
	}
	var out DeviceCode
	if err := json.Unmarshal(raw, &out); err != nil {
		return DeviceCode{}, fmt.Errorf("yandex: device code: %w", err)
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return DeviceCode{}, errors.New("yandex: device code response incomplete")
	}
	if out.VerificationURL == "" {
		out.VerificationURL = "https://oauth.yandex.ru/device"
	}
	if out.Interval < 1 {
		out.Interval = 5
	}
	return out, nil
}

// PollDeviceToken asks once whether the user confirmed the device code.
// pending is true while waiting; token is set on success.
func (c *Client) PollDeviceToken(ctx context.Context, deviceCode string) (token string, pending bool, err error) {
	deviceCode = strings.TrimSpace(deviceCode)
	if deviceCode == "" {
		return "", false, errors.New("yandex: device code is required")
	}
	form := url.Values{
		"grant_type":    {"device_code"},
		"code":          {deviceCode},
		"client_id":     {MusicClientID},
		"client_secret": {MusicClientSecret},
	}
	raw, status, err := c.oauthFormStatus(ctx, "/token", form)
	if err != nil {
		return "", false, err
	}
	var env struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(raw, &env)
	switch {
	case env.AccessToken != "":
		return env.AccessToken, false, nil
	case env.Error == "authorization_pending" || env.Error == "slow_down":
		return "", true, nil
	case env.Error != "":
		return "", false, fmt.Errorf("yandex: oauth %s", env.Error)
	case status >= 300:
		return "", false, fmt.Errorf("yandex: oauth http %d", status)
	default:
		return "", true, nil
	}
}

func (c *Client) oauthForm(ctx context.Context, path string, form url.Values) ([]byte, error) {
	raw, _, err := c.oauthFormStatus(ctx, path, form)
	return raw, err
}

func (c *Client) oauthFormStatus(ctx context.Context, path string, form url.Values) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.oauth()+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, res.StatusCode, err
	}
	return raw, res.StatusCode, nil
}

func randomDeviceID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
