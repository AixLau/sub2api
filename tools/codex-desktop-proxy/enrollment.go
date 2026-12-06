package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const deviceAPI = "https://aixlau.me/api/v1/desktop-proxy/"

var deviceClient = &http.Client{
	Timeout: 12 * time.Second, Transport: &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func validDeviceCredential(user, token string) bool {
	id, err := strconv.ParseInt(user, 10, 64)
	if err != nil || id <= 0 || user != strconv.FormatInt(id, 10) {
		return false
	}
	return validToken(token)
}

func validToken(token string) bool {
	if len(token) != 43 {
		return false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(data) == 32
}

func redeemSetupCode(ctx context.Context, code string) (string, error) {
	if !validToken(code) {
		return "", errors.New("Copy a new setup instruction from the AixLau API Keys page.")
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, deviceAPI+"enroll", nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+code)
	response, err := deviceClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("connect to aixlau.me for device authorization: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		switch response.StatusCode {
		case http.StatusConflict:
			return "", errors.New("Device limit reached. Revoke an old device in the AixLau API Keys page.")
		case http.StatusUnauthorized:
			return "", errors.New("Setup code expired or already used. Copy a new instruction from AixLau.")
		case http.StatusForbidden:
			return "", errors.New("The API key linked to this setup code is not eligible for desktop proxy access.")
		default:
			return "", fmt.Errorf("device authorization returned HTTP %d", response.StatusCode)
		}
	}
	var result struct {
		Code int `json:"code"`
		Data struct {
			User  string `json:"username"`
			Token string `json:"credential"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result); err != nil {
		return "", fmt.Errorf("read device authorization: %w", err)
	}
	if result.Code != 0 || !validDeviceCredential(result.Data.User, result.Data.Token) {
		return "", errors.New("The server returned an invalid device grant.")
	}
	return result.Data.User + ":" + result.Data.Token, nil
}

func releaseDevice(credential string) error {
	request, err := http.NewRequest(http.MethodDelete, deviceAPI+"enrollment", nil)
	if err != nil {
		return err
	}
	user, token, _ := strings.Cut(credential, ":")
	request.SetBasicAuth(user, token)
	response, err := deviceClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("device revocation returned HTTP %d", response.StatusCode)
	}
	return nil
}

func enrollmentCredential() (string, error) {
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 96)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read desktop proxy setup code: %w", err)
	}
	return redeemSetupCode(context.Background(), strings.TrimSpace(line))
}

func credentialDialer(credential string) (tunnelDialer, error) {
	username, token, ok := strings.Cut(credential, ":")
	if !ok || !validDeviceCredential(username, token) {
		return tunnelDialer{}, errors.New("A desktop proxy device grant is required.")
	}
	return newTunnelDialer(username, token), nil
}

func checkUpstream(dialer tunnelDialer) error {
	const target = "ab.chatgpt.com"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, _, err := dialer.open(ctx, target+":443")
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := tls.Client(conn, &tls.Config{ServerName: target, MinVersion: tls.VersionTLS12}).HandshakeContext(ctx); err != nil {
		return fmt.Errorf("verify the official HTTPS endpoint through 222: %w", err)
	}
	return nil
}
