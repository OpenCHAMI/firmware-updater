package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/user/firmware-updater/pkg/firmwareimages"
	"github.com/user/firmware-updater/pkg/firmwareproxy"
)

func TestFirmwareImageAPIUsesConfiguredRegistry(t *testing.T) {
	var mu sync.Mutex
	var manifest []byte
	blobs := make(map[string][]byte)
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v2/firmware/ilo/tags/list":
			_, _ = io.WriteString(w, `{"name":"firmware/ilo","tags":["3.0.1"]}`)
		case strings.HasPrefix(r.URL.Path, "/v2/firmware/ilo/manifests/"):
			switch r.Method {
			case http.MethodPut:
				var err error
				manifest, err = io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Docker-Content-Digest", digest.FromBytes(manifest).String())
				w.WriteHeader(http.StatusCreated)
			case http.MethodDelete:
				manifest = nil
				w.WriteHeader(http.StatusAccepted)
			default:
				if manifest == nil {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
				w.Header().Set("Docker-Content-Digest", digest.FromBytes(manifest).String())
				_, _ = w.Write(manifest)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v2/firmware/ilo/blobs/uploads/":
			w.Header().Set("Location", "/v2/firmware/ilo/blobs/uploads/test")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPut && r.URL.Path == "/v2/firmware/ilo/blobs/uploads/test":
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			blobs[r.URL.Query().Get("digest")] = data
			w.Header().Set("Docker-Content-Digest", r.URL.Query().Get("digest"))
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v2/firmware/ilo/blobs/"):
			data, ok := blobs[strings.TrimPrefix(r.URL.Path, "/v2/firmware/ilo/blobs/")]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(data)
		case r.Method == http.MethodHead && strings.HasPrefix(r.URL.Path, "/v2/firmware/ilo/blobs/"):
			digestValue := strings.TrimPrefix(r.URL.Path, "/v2/firmware/ilo/blobs/")
			data, ok := blobs[digestValue]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Docker-Content-Digest", digestValue)
		default:
			t.Errorf("unexpected registry request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer registry.Close()
	repository := strings.TrimPrefix(registry.URL, "https://") + "/firmware/ilo"
	t.Setenv(firmwareproxy.EnvRegistryHost, repository)
	t.Setenv("FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS", "true")
	router := chi.NewRouter()
	RegisterFirmwareImageRoutes(router)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("metadata", `{"tag":"3.0.1","version":"3.0.1","targets":["BMC"],"models":["test-model"]}`); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "firmware.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("firmware")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/firmwareimages/", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", response.Code, response.Body)
	}
	var image firmwareimages.FirmwareImage
	if err := json.Unmarshal(response.Body.Bytes(), &image); err != nil {
		t.Fatal(err)
	}
	if image.Spec.Repository != repository || image.Metadata.Name != repository+":3.0.1" {
		t.Fatalf("response must identify the configured repository: %+v", image)
	}
	for _, path := range []string{
		"/firmwareimages/",
		"/firmwareimages/search?latest=true",
		"/firmwareimages/image?tag=3.0.1",
	} {
		response = httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"repository":"`+repository+`"`) {
			t.Errorf("%s: %d %s", path, response.Code, response.Body)
		}
	}
	resolved, err := firmwareproxy.ResolvePayload(context.Background(), repository+":3.0.1")
	if err != nil || resolved.OCIReference != repository+":3.0.1" {
		t.Fatalf("resolve: %+v, %v", resolved, err)
	}
	byDigest, err := firmwareproxy.ResolvePayload(context.Background(), repository+"@"+image.Status.Digest)
	if err != nil || byDigest.Digest != resolved.Digest {
		t.Fatalf("resolve digest: %+v, %v", byDigest, err)
	}
	if _, err := firmwareproxy.ResolvePayload(context.Background(), repository+"/other:3.0.1"); err == nil {
		t.Fatal("resolved an image outside the configured repository")
	}
	discovered, err := firmwareproxy.ResolvePayloadFromDiscovery(context.Background(), "BMC", "latest")
	if err != nil || discovered.OCIReference != repository+":3.0.1" {
		t.Fatalf("discovery: %+v, %v", discovered, err)
	}
	inventory, _, err := firmwareproxy.ResolvePayloadFromInventory(context.Background(), []string{"BMC"}, "test-model", "", "1.0.0")
	if err != nil || inventory.OCIReference != repository+":3.0.1" {
		t.Fatalf("inventory discovery: %+v, %v", inventory, err)
	}
	stream, _, err := firmwareproxy.StreamPayloadLayer(context.Background(), resolved.Digest)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(stream)
	stream.Close()
	if err != nil || string(payload) != "firmware" {
		t.Fatalf("payload: %q, %v", payload, err)
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/firmwareimages/?tag=3.0.1", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", response.Code, response.Body)
	}

}

func TestFirmwareImageAPIReportsMissingRegistryConfiguration(t *testing.T) {
	t.Setenv(firmwareproxy.EnvRegistryHost, "")
	router := chi.NewRouter()
	RegisterFirmwareImageRoutes(router)
	for _, path := range []string{
		"/firmwareimages/",
		"/firmwareimages/search?latest=true",
		"/firmwareimages/image?tag=v1",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), firmwareproxy.EnvRegistryHost) {
			t.Errorf("%s: %d %s", path, response.Code, response.Body)
		}
	}
}

func TestFirmwareImageAPIListsEmptyRepository(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus int
	}{
		{"missing repository", http.StatusNotFound, `{"errors":[{"code":"NAME_UNKNOWN","message":"repository name not known to registry"}]}`, http.StatusOK},
		{"empty repository", http.StatusOK, `{"name":"firmware","tags":null}`, http.StatusOK},
		{"other not found", http.StatusNotFound, `{"errors":[{"code":"UNSUPPORTED","message":"not supported"}]}`, http.StatusNotFound},
		{"multiple errors", http.StatusNotFound, `{"errors":[{"code":"NAME_UNKNOWN"},{"code":"DENIED"}]}`, http.StatusNotFound},
		{"unauthorized", http.StatusForbidden, `{"errors":[{"code":"DENIED","message":"access denied"}]}`, http.StatusBadRequest},
		{"registry failure", http.StatusInternalServerError, `{"errors":[{"code":"UNKNOWN","message":"registry error"}]}`, http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v2/firmware/tags/list" {
					t.Errorf("unexpected registry request: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer registry.Close()
			t.Setenv(firmwareproxy.EnvRegistryHost, strings.TrimPrefix(registry.URL, "https://")+"/firmware")
			t.Setenv("FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS", "true")
			router := chi.NewRouter()
			RegisterFirmwareImageRoutes(router)
			for _, path := range []string{"/firmwareimages/", "/firmwareimages/search?latest=true", "/firmwareimages/search?model=example"} {
				response := httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != tt.wantStatus {
					t.Errorf("%s: got %d %s, want %d", path, response.Code, response.Body, tt.wantStatus)
				} else if tt.wantStatus == http.StatusOK && strings.TrimSpace(response.Body.String()) != "[]" {
					t.Errorf("%s: got %s, want []", path, response.Body)
				}
			}
		})
	}
}

func TestFirmwareImageAPIReportsLaterPageFailure(t *testing.T) {
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.RawQuery == "" {
			w.Header().Set("Link", `</v2/firmware/tags/list?last=next>; rel="next"`)
			_, _ = io.WriteString(w, `{"name":"firmware","tags":[]}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"errors":[{"code":"NAME_UNKNOWN","message":"repository disappeared"}]}`)
	}))
	defer registry.Close()
	t.Setenv(firmwareproxy.EnvRegistryHost, strings.TrimPrefix(registry.URL, "https://")+"/firmware")
	t.Setenv("FIRMWARE_UPDATER_REPOSITORY_INSECURE_TLS", "true")
	router := chi.NewRouter()
	RegisterFirmwareImageRoutes(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/firmwareimages/", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("got %d %s, want 404", response.Code, response.Body)
	}
}

func TestFirmwareImageAPIRejectsRegistryHosts(t *testing.T) {
	t.Setenv(firmwareproxy.EnvRegistryHost, "configured:5000/firmware")
	router := chi.NewRouter()
	RegisterFirmwareImageRoutes(router)
	for _, target := range []struct{ method, path string }{
		{http.MethodGet, "/firmwareimages/?repository=other:5000/firmware"},
		{http.MethodGet, "/firmwareimages/search?repository=other:5000/firmware&latest=true"},
		{http.MethodGet, "/firmwareimages/image?repository=other:5000/firmware&tag=v1"},
		{http.MethodDelete, "/firmwareimages/?repository=other:5000/firmware&tag=v1"},
		{http.MethodGet, "/firmwareimages/?repository=firmware"},
		{http.MethodGet, "/firmwareimages/?repository="},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(target.method, target.path, nil))
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s %s: %d %s", target.method, target.path, response.Code, response.Body)
		}
		for _, metadata := range []string{
			`{"repository":"firmware","tag":"v1","version":"1.0.0","targets":["BMC"]}`,
			`{"repository":null,"tag":"v1","version":"1.0.0","targets":["BMC"]}`,
			`{"tag":"v1"} {"tag":"v2"}`,
		} {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			if err := writer.WriteField("metadata", metadata); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/firmwareimages/", &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "metadata JSON") {
				t.Errorf("%s: %d %s", metadata, response.Code, response.Body)
			}
		}
	}
}
