package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

type profileStore struct {
	user   User
	fileID *string
	calls  int
	err    error
}

func (s *profileStore) UpdateDisplayName(_ context.Context, _ int64, name string) (User, error) {
	s.calls++
	s.user.DisplayName = name
	return s.user, nil
}

func (s *profileStore) SetAvatar(_ context.Context, _ int64, url, fileID *string) (User, *string, error) {
	s.calls++
	if s.err != nil {
		return User{}, nil, s.err
	}
	previous := s.fileID
	s.user.AvatarURL, s.fileID = url, fileID
	return s.user, previous, nil
}

func profileRequest(p *Profile, method, path, contentType string, body io.Reader) *httptest.ResponseRecorder {
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), User{ID: 7})))
		})
	})
	RegisterProfile(router, p)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, body)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	router.ServeHTTP(w, r)
	return w
}

func photoForm(t *testing.T, field string, data []byte) (string, io.Reader) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile(field, "me.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = form.Close()
	return form.FormDataContentType(), &body
}

func TestUpdateDisplayName(t *testing.T) {
	store := &profileStore{user: User{ID: 7}}
	p := NewProfile(store, "")
	thai := strings.Repeat("ก", 200) // 600 bytes, 200 characters
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"display_name":"  Mina  "}`, http.StatusOK},
		{`{"display_name":"` + thai + `"}`, http.StatusOK},
		{`{"display_name":"` + thai + `ก"}`, http.StatusBadRequest},
		{`{"display_name":"   "}`, http.StatusBadRequest},
		{`{}`, http.StatusBadRequest},
		{`{"avatar_url":"https://evil.example/a.jpg"}`, http.StatusBadRequest},
		{`{"display_name":"Mina","avatar_url":"https://x/a.jpg"}`, http.StatusBadRequest},
	} {
		if w := profileRequest(p, http.MethodPatch, "/me", "application/json", strings.NewReader(tc.body)); w.Code != tc.want {
			t.Errorf("%.40s: status %d: %s", tc.body, w.Code, w.Body.String())
		}
	}
	if store.calls != 2 || store.user.DisplayName != thai {
		t.Fatalf("only valid names should be saved: %d calls, %q", store.calls, store.user.DisplayName)
	}
}

func TestAvatarUpload(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	providerCalls, providerStatus, providerBody := 0, http.StatusOK, ""
	var deleted []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if r.Method == http.MethodDelete {
			if user != "private" || password != "" {
				t.Error("delete without the private key")
			}
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/files/"))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		providerCalls++
		file, header, err := r.FormFile("file")
		if user != "private" || password != "" || err != nil || header.Filename != "avatar.png" || r.FormValue("fileName") != "avatar.png" || r.FormValue("folder") != "/avatars" {
			t.Errorf("bad provider request: user %q, err %v", user, err)
		}
		if got, _ := io.ReadAll(file); !bytes.Equal(got, png) {
			t.Error("photo bytes changed on the way to the provider")
		}
		w.WriteHeader(providerStatus)
		if providerBody == "" {
			_, _ = fmt.Fprintf(w, `{"url":"https://ik.imagekit.io/demo/avatars/avatar_%d.png","fileId":"file-%d"}`, providerCalls, providerCalls)
			return
		}
		_, _ = io.WriteString(w, providerBody)
	}))
	defer provider.Close()

	store := &profileStore{user: User{ID: 7}}
	p := NewProfile(store, "private")
	p.uploadURL, p.filesURL = provider.URL+"/upload", provider.URL+"/files/"
	upload := func(field string, data []byte) *httptest.ResponseRecorder {
		contentType, body := photoForm(t, field, data)
		return profileRequest(p, http.MethodPut, "/me/avatar", contentType, body)
	}

	if w := profileRequest(NewProfile(store, ""), http.MethodPut, "/me/avatar", "", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured upload: status %d", w.Code)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"not an image":  upload("photo", []byte("<html>hello</html>")),
		"empty":         upload("photo", nil),
		"too large":     upload("photo", append(png, make([]byte, maxPhotoBytes)...)),
		"wrong field":   upload("file", png),
		"not multipart": profileRequest(p, http.MethodPut, "/me/avatar", "application/json", strings.NewReader(`{}`)),
	} {
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d: %s", name, w.Code, w.Body.String())
		}
	}
	if providerCalls != 0 || store.calls != 0 {
		t.Fatal("rejected photos reached the provider or the store")
	}

	if w := upload("photo", png); w.Code != http.StatusOK || store.user.AvatarURL == nil || *store.user.AvatarURL != "https://ik.imagekit.io/demo/avatars/avatar_1.png" || len(deleted) != 0 {
		t.Fatalf("upload: status %d: %s, deleted %v", w.Code, w.Body.String(), deleted)
	}
	// Replacing the photo deletes the old file; removing it deletes the current one.
	if w := upload("photo", png); w.Code != http.StatusOK || *store.fileID != "file-2" || strings.Join(deleted, ",") != "file-1" {
		t.Fatalf("replace: status %d, deleted %v", w.Code, deleted)
	}
	if w := profileRequest(p, http.MethodDelete, "/me/avatar", "", nil); w.Code != http.StatusOK || store.user.AvatarURL != nil || strings.Join(deleted, ",") != "file-1,file-2" {
		t.Fatalf("remove: status %d: %s, deleted %v", w.Code, w.Body.String(), deleted)
	}
	// A failed save must not leave the new upload behind.
	store.err = errors.New("database down")
	if w := upload("photo", png); w.Code != http.StatusInternalServerError || strings.Join(deleted, ",") != "file-1,file-2,file-3" {
		t.Fatalf("failed save: status %d, deleted %v", w.Code, deleted)
	}
	store.err = nil

	saved := store.calls
	for _, failure := range []struct {
		status int
		body   string
	}{
		{http.StatusInternalServerError, `{"message":"secret provider detail"}`},
		{http.StatusOK, `{"url":"http://insecure.example/a.png","fileId":"bad-url"}`},
		{http.StatusOK, `{"url":"https://ik.imagekit.io/demo/a.png"}`},
		{http.StatusOK, `not json`},
	} {
		providerStatus, providerBody = failure.status, failure.body
		w := upload("photo", png)
		if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("provider failure %d %s: status %d: %s", failure.status, failure.body, w.Code, w.Body.String())
		}
	}
	if store.calls != saved {
		t.Fatal("a failed upload changed the saved photo")
	}
	if deleted[len(deleted)-1] != "bad-url" {
		t.Fatalf("an unusable upload was left in ImageKit: %v", deleted)
	}
}

func TestAvatarCleanupDeadline(t *testing.T) {
	for _, scenario := range []string{"disconnected", "near deadline", "no response time"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			latest := time.Now().Add(2 * time.Second)
			if scenario == "disconnected" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			} else {
				deadline := time.Now().Add(time.Second)
				if scenario == "no response time" {
					deadline = time.Now()
				}
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, deadline)
				defer cancel()
				latest = deadline.Add(-250 * time.Millisecond)
			}
			previous, avatar, fileID := "old-file", "https://example.com/new.jpg", "new-file"
			store := &profileStore{fileID: &previous}
			p := NewProfile(store, "private")
			called := false
			p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				called = true
				deadline, ok := r.Context().Deadline()
				if !ok || (scenario == "disconnected" && time.Until(deadline) > 2*time.Second) || (scenario != "disconnected" && deadline.After(latest)) {
					t.Fatal("cleanup did not bound its deadline and reserve response time")
				}
				if r.Context().Err() != nil {
					t.Fatal("client disconnect canceled cleanup")
				}
				if store.user.AvatarURL == nil || *store.user.AvatarURL != avatar {
					t.Fatal("cleanup ran before the photo was saved")
				}
				<-r.Context().Done() // A stalled provider must not hold the response indefinitely.
				return nil, r.Context().Err()
			})}
			w := httptest.NewRecorder()
			p.setAvatar(w, httptest.NewRequest(http.MethodPut, "/me/avatar", nil).WithContext(ctx), 7, &avatar, &fileID)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), avatar) {
				t.Fatalf("cleanup failure hid the saved profile: %d %s", w.Code, w.Body.String())
			}
			if called != (scenario != "no response time") {
				t.Fatal("cleanup should be skipped when no response time remains")
			}
		})
	}
}
