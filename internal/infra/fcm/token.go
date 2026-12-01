// Package fcm реализует провайдер push FCM HTTP v1 без SDK: токен доступа
// получается из service account JSON по OAuth2, сообщение отправляется
// методом `messages:send`.
//
// Ключи и токены читаются только из файла, путь к которому задан окружением;
// в журнал попадают только отпечаток токена устройства и платформа.
package fcm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// OAuth-константы обмена токена доступа FCM.
const (
	jwtGrantType = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	fcmScope     = "https://www.googleapis.com/auth/firebase.messaging"
	tokenTTL     = time.Hour
	maxTokenBody = 1 << 16
)

// ErrCredentials — файл кредов недоступен или некорректен.
var ErrCredentials = errors.New("кредиты FCM недоступны")

// Credentials — поля service account JSON для OAuth-обмена.
type Credentials struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// TokenSource — источник токена доступа OAuth2.
type TokenSource interface {
	AccessToken(ctx context.Context) (string, error)
}

// StaticSource — источник с заранее заданным токеном (тесты и демонстрация).
type StaticSource struct {
	Token string
}

// AccessToken возвращает заданный токен.
func (s StaticSource) AccessToken(context.Context) (string, error) { return s.Token, nil }

// ServiceAccountSource — токен доступа из service account JSON.
//
// Токен и приватный ключ не логируются; значение кешируется до истечения.
type ServiceAccountSource struct {
	path   string
	client *http.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

var _ TokenSource = (*ServiceAccountSource)(nil)

// NewServiceAccountSource создаёт источник токена из файла кредов.
func NewServiceAccountSource(path string, timeout time.Duration) *ServiceAccountSource {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	return &ServiceAccountSource{path: path, client: &http.Client{Timeout: timeout}}
}

// AccessToken возвращает действующий токен доступа.
func (s *ServiceAccountSource) AccessToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.token != "" && time.Now().Before(s.expiresAt) {
		return s.token, nil
	}

	credentials, err := loadCredentials(s.path)
	if err != nil {
		return "", err
	}

	assertion, err := jwtAssertion(credentials, time.Now())
	if err != nil {
		return "", err
	}

	form := url.Values{}
	form.Set("grant_type", jwtGrantType)
	form.Set("assertion", assertion)

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, credentials.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", ErrCredentials
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	response, err := s.client.Do(request)
	if err != nil {
		return "", ErrCredentials
	}
	defer func() { _ = response.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxTokenBody))
	if err != nil || response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", ErrCredentials
	}

	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.AccessToken == "" {
		return "", ErrCredentials
	}

	lifetime := tokenTTL
	if payload.ExpiresIn > 0 {
		lifetime = time.Duration(payload.ExpiresIn) * time.Second
	}

	s.token = payload.AccessToken
	s.expiresAt = time.Now().Add(lifetime - time.Minute)

	return s.token, nil
}

// loadCredentials читает обязательные поля файла service account.
func loadCredentials(path string) (Credentials, error) {
	// Путь к файлу service account задаёт конфигурация сервиса.
	raw, err := os.ReadFile(path) //nolint:gosec // путь из конфигурации
	if err != nil {
		return Credentials{}, ErrCredentials
	}

	var credentials Credentials
	if err := json.Unmarshal(raw, &credentials); err != nil {
		return Credentials{}, ErrCredentials
	}

	if credentials.ClientEmail == "" || credentials.PrivateKey == "" || credentials.TokenURI == "" {
		return Credentials{}, ErrCredentials
	}

	return credentials, nil
}

// jwtAssertion собирает подписанный RS256 JWT для OAuth-обмена.
func jwtAssertion(credentials Credentials, now time.Time) (string, error) {
	header, err := encodeSegment(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", ErrCredentials
	}

	claims, err := encodeSegment(map[string]any{
		"iss":   credentials.ClientEmail,
		"scope": fcmScope,
		"aud":   credentials.TokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(tokenTTL).Unix(),
	})
	if err != nil {
		return "", ErrCredentials
	}

	key, err := parsePrivateKey(credentials.PrivateKey)
	if err != nil {
		return "", ErrCredentials
	}

	signing := header + "." + claims
	digest := sha256.Sum256([]byte(signing))

	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", ErrCredentials
	}

	return signing + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// encodeSegment кодирует часть JWT в base64url.
func encodeSegment(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

// parsePrivateKey разбирает приватный ключ RSA из PEM.
func parsePrivateKey(value string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(value))
	if block == nil {
		return nil, fmt.Errorf("%w: PEM-блок ключа", ErrCredentials)
	}

	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PrivateKey); ok {
			return rsaKey, nil
		}
	}

	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: ключ RSA", ErrCredentials)
	}

	return key, nil
}
