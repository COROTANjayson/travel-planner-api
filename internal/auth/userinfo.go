package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

var errProfileUnauthorized = errors.New("profile identity does not match the access token")
var errProfileUnavailable = errors.New("profile unavailable")

// profileTTL caps how long a profile is reused across a subject's tokens.
const profileTTL = 15 * time.Minute

type cachedProfile struct {
	profile claims
	token   [32]byte // hash of the access token that fetched it
	expires time.Time
}

// userInfo returns the subject's /userinfo profile. Profiles are cached per subject
// (every page load gets a new access token) and concurrent lookups share one request,
// because Auth0 rate-limits /userinfo per user. An unverified profile is refetched for
// a new token so verifying the email and signing in again takes effect immediately.
func (a *Auth) userInfo(ctx context.Context, issuer, subject, authorization string, tokenExpiry time.Time) (*claims, error) {
	token := sha256.Sum256([]byte(authorization))
	a.profileMu.Lock()
	cached, ok := a.profiles[subject]
	a.profileMu.Unlock()
	if ok && time.Now().Before(cached.expires) && (cached.profile.EmailVerified || cached.token == token) {
		return &cached.profile, nil
	}
	result, err, _ := a.profileLookups.Do(subject, func() (any, error) {
		// Detached from the first caller's cancellation: other requests share this lookup.
		return a.fetchUserInfo(context.WithoutCancel(ctx), issuer, subject, authorization)
	})
	if errors.Is(err, errProfileUnavailable) && ok {
		return &cached.profile, nil // provider outage or rate limit: keep the last known profile
	}
	if err != nil {
		return nil, err
	}
	profile := result.(claims)
	a.profileMu.Lock()
	// shortcut: clear the bounded cache at 256 subjects; use LRU if cache churn becomes measurable.
	if len(a.profiles) >= 256 {
		clear(a.profiles)
	}
	expires := time.Now().Add(profileTTL)
	if tokenExpiry.Before(expires) {
		expires = tokenExpiry
	}
	a.profiles[subject] = cachedProfile{profile: profile, token: token, expires: expires}
	a.profileMu.Unlock()
	return &profile, nil
}

func (a *Auth) fetchUserInfo(ctx context.Context, issuer, subject, authorization string) (claims, error) {
	// The issuer is trusted only after CheckJWT has validated issuer/audience/signature.
	endpoint, err := url.JoinPath(issuer, "userinfo")
	if err != nil {
		return claims{}, errProfileUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return claims{}, errProfileUnavailable
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Accept", "application/json")
	response, err := a.profileClient.Do(req)
	if err != nil {
		return claims{}, errProfileUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return claims{}, errProfileUnauthorized
	}
	if response.StatusCode != http.StatusOK {
		return claims{}, errProfileUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return claims{}, errProfileUnavailable
	}
	var info struct {
		claims
		Subject string `json:"sub"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return claims{}, errProfileUnavailable
	}
	if info.Subject != subject {
		return claims{}, errProfileUnauthorized
	}
	if len(info.Email) > 320 || utf8.RuneCountInString(info.Name) > 200 || strings.ContainsRune(info.Email+info.Name, 0) {
		return claims{}, errProfileUnavailable
	}
	return info.claims, nil
}
