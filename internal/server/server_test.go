package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/teo-garcia/gin-template-monolith/internal/config"
	"github.com/teo-garcia/gin-template-monolith/internal/modules/tasks"
	"github.com/teo-garcia/gin-template-monolith/internal/server"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/httpx"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/metrics"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/middleware"
)

// These tests exercise the assembled router, so they assert the wire contract
// every other backend template in the portfolio also emits.

func testConfig() config.Config {
	cfg := config.Config{}
	cfg.App = config.App{
		Env: "test", Name: "Gin Monolith Template", Port: 3000,
		APIPrefix: "/api/v1", Version: "1",
		ShutdownTimeout: 10 * time.Second, RequestTimeout: 30 * time.Second,
		DocsEnabled: true,
	}
	cfg.CORS = config.CORS{Enabled: true, Origins: []string{"http://localhost:3000"}}
	// The portfolio test default is a high limit so unrelated tests are never
	// throttled by accident.
	cfg.Throttle = config.Throttle{TTL: 60, Limit: 1000}
	cfg.Metrics = config.Metrics{Enabled: true}
	cfg.Log = config.Log{Level: "error", JSON: true}
	return cfg
}

func newTestServer(t *testing.T, seed ...tasks.Task) http.Handler {
	t.Helper()
	return server.New(testConfig(), server.Dependencies{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics:        metrics.New(),
		TaskRepository: newMemoryRepository(seed...),
	})
}

func do(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response is not JSON: %v\nbody: %s", err, rec.Body.String())
	}
	return out
}

// --- Success envelope ---------------------------------------------------

func TestSuccessEnvelopeShape(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/api/v1/tasks?page=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", rec.Code, rec.Body.String())
	}

	body := decode(t, rec)
	if body["success"] != true {
		t.Errorf("success = %v, want true", body["success"])
	}
	if body["statusCode"] != float64(200) {
		t.Errorf("statusCode = %v, want 200", body["statusCode"])
	}
	if body["method"] != http.MethodGet {
		t.Errorf("method = %v, want GET", body["method"])
	}
	// `path` must include the query string, matching the other templates.
	if body["path"] != "/api/v1/tasks?page=1" {
		t.Errorf("path = %v, want the path including the query string", body["path"])
	}
	if _, ok := body["timestamp"].(string); !ok {
		t.Error("timestamp is missing or not a string")
	}
	if _, ok := body["data"]; !ok {
		t.Error("data key is missing")
	}

	meta, ok := body["meta"].(map[string]any)
	if !ok {
		t.Fatal("meta is missing")
	}
	if meta["version"] != "1" {
		t.Errorf("meta.version = %v, want 1", meta["version"])
	}
	if id, _ := meta["requestId"].(string); id == "" {
		t.Error("meta.requestId is empty; correlation would be impossible")
	}
}

func TestPaginationContract(t *testing.T) {
	t.Parallel()

	handler := newTestServer(t,
		tasks.Task{ID: "a", Title: "A", Status: tasks.StatusPending},
		tasks.Task{ID: "b", Title: "B", Status: tasks.StatusCompleted},
	)

	rec := do(t, handler, http.MethodGet, "/api/v1/tasks?page=2&pageSize=1", "")

	data, ok := decode(t, rec)["data"].(map[string]any)
	if !ok {
		t.Fatal("data is not an object; list endpoints return {data, meta}")
	}
	meta, ok := data["meta"].(map[string]any)
	if !ok {
		t.Fatal("data.meta is missing")
	}

	if meta["page"] != float64(2) {
		t.Errorf("meta.page = %v, want 2", meta["page"])
	}
	if meta["pageSize"] != float64(1) {
		t.Errorf("meta.pageSize = %v, want 1", meta["pageSize"])
	}
	if _, ok := meta["total"]; !ok {
		t.Error("meta.total is missing")
	}
}

func TestInvalidQueriesAreUnprocessable(t *testing.T) {
	t.Parallel()

	handler := newTestServer(t)
	for _, query := range []string{
		"page=0", "page=-1", "page=abc", "pageSize=0", "pageSize=101", "pageSize=100000",
		"status=nope", "priority=abc", "priority=99",
	} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			rec := do(t, handler, http.MethodGet, "/api/v1/tasks?"+query, "")
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestInvalidBodiesMapToTheRightStatus(t *testing.T) {
	t.Parallel()

	handler := newTestServer(t, tasks.Task{ID: "t1", Title: "Existing", Status: tasks.StatusPending})
	cases := []struct {
		name        string
		method      string
		path        string
		body        string
		contentType string
		want        int
	}{
		{"numeric title", http.MethodPost, "/api/v1/tasks", `{"title":123}`, "application/json", 422},
		{"array body", http.MethodPost, "/api/v1/tasks", `[1]`, "application/json", 422},
		{"unknown field", http.MethodPost, "/api/v1/tasks", `{"title":"a","extra":1}`, "application/json", 422},
		{"null character", http.MethodPost, "/api/v1/tasks", `{"title":"a\u0000b"}`, "application/json", 422},
		{"null title", http.MethodPost, "/api/v1/tasks", `{"title":null}`, "application/json", 422},
		{"title over 255", http.MethodPost, "/api/v1/tasks", `{"title":"` + strings.Repeat("x", 256) + `"}`, "application/json", 422},
		{"blank title on patch", http.MethodPatch, "/api/v1/tasks/t1", `{"title":"   "}`, "application/json", 422},
		{"blank title", http.MethodPost, "/api/v1/tasks", `{"title":"  "}`, "application/json", 422},
		{"long description", http.MethodPost, "/api/v1/tasks", `{"title":"a","description":"` + strings.Repeat("x", 2001) + `"}`, "application/json", 422},
		{"unknown status", http.MethodPost, "/api/v1/tasks", `{"title":"a","status":"nope"}`, "application/json", 422},
		{"wrong type on patch", http.MethodPatch, "/api/v1/tasks/t1", `{"description":5}`, "application/json", 422},
		{"patch null character", http.MethodPatch, "/api/v1/tasks/t1", `{"description":"a\u0000"}`, "application/json", 422},
		{"broken json", http.MethodPost, "/api/v1/tasks", `{"title":`, "application/json", 400},
		{"trailing value", http.MethodPost, "/api/v1/tasks", `{"title":"a"} {}`, "application/json", 400},
		{"empty body", http.MethodPost, "/api/v1/tasks", ``, "application/json", 400},
		{"plain text", http.MethodPost, "/api/v1/tasks", `title=a`, "text/plain", 415},
		{"huge body", http.MethodPost, "/api/v1/tasks", `{"title":"` + strings.Repeat("x", 2<<20) + `"}`, "application/json", 413},
		{"null byte id", http.MethodGet, "/api/v1/tasks/a%00b", ``, "", 404},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %.200s", rec.Code, tc.want, rec.Body)
			}
			body := decode(t, rec)
			if body["success"] != false || body["statusCode"] != float64(tc.want) {
				t.Errorf("body is not the error envelope for %d: %.200s", tc.want, rec.Body)
			}
		})
	}
}

func TestTitleAcceptsUpTo255Characters(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodPost, "/api/v1/tasks", `{"title":"`+strings.Repeat("x", 255)+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %.200s", rec.Code, rec.Body)
	}
}

func TestPatchDescriptionNullClearsAndOmissionKeeps(t *testing.T) {
	t.Parallel()

	handler := newTestServer(t)
	created := decode(t, do(t, handler, http.MethodPost, "/api/v1/tasks",
		`{"title":"T","description":"kept","priority":3}`))["data"].(map[string]any)
	path := "/api/v1/tasks/" + created["id"].(string)

	kept := decode(t, do(t, handler, http.MethodPatch, path, `{"title":"Renamed"}`))["data"].(map[string]any)
	if kept["description"] != "kept" {
		t.Errorf("description = %v, want it unchanged when omitted", kept["description"])
	}

	rec := do(t, handler, http.MethodPatch, path, `{"description":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for description null: %s", rec.Code, rec.Body)
	}
	read := decode(t, do(t, handler, http.MethodGet, path, ""))["data"].(map[string]any)
	if value, present := read["description"]; !present || value != nil {
		t.Errorf("description = %v (present=%v), want an explicit null", value, present)
	}
}

// --- Error envelope -----------------------------------------------------

func TestErrorEnvelopeShape(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/api/v1/tasks/does-not-exist", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404\nbody: %s", rec.Code, rec.Body.String())
	}

	body := decode(t, rec)
	if body["success"] != false {
		t.Errorf("success = %v, want false", body["success"])
	}
	if body["statusCode"] != float64(404) {
		t.Errorf("statusCode = %v, want 404", body["statusCode"])
	}
	if body["error"] != "NotFoundError" {
		t.Errorf("error = %v, want NotFoundError", body["error"])
	}
	if _, ok := body["message"].(string); !ok {
		t.Error("message is missing")
	}
	meta, ok := body["meta"].(map[string]any)
	if !ok {
		t.Fatal("meta is missing on the error envelope")
	}
	if id, _ := meta["requestId"].(string); id == "" {
		t.Error("meta.requestId is empty on the error path")
	}
}

func TestValidationErrorCarriesFieldDetail(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodPost, "/api/v1/tasks", `{"description":"no title"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422\nbody: %s", rec.Code, rec.Body.String())
	}

	body := decode(t, rec)
	if body["error"] != "ValidationError" {
		t.Errorf("error = %v, want ValidationError", body["error"])
	}
	fields, ok := body["errors"].(map[string]any)
	if !ok {
		t.Fatal("errors is missing; validation failures must name the bad fields")
	}
	// The key must be the JSON name the client sent, not the Go struct field,
	// and each field maps to a list of messages.
	messages, ok := fields["title"].([]any)
	if !ok || len(messages) == 0 {
		t.Errorf("errors = %v, want a list of messages under the `title` key", fields)
	}
}

func TestEveryValidationFailureUsesTheSameShape(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ method, path, body, field string }{
		"query parameter": {http.MethodGet, "/api/v1/tasks?page=0", "", "page"},
		"unknown field":   {http.MethodPost, "/api/v1/tasks", `{"title":"a","extra":1}`, "extra"},
		"wrong type":      {http.MethodPost, "/api/v1/tasks", `{"title":1}`, "title"},
		"not an object":   {http.MethodPost, "/api/v1/tasks", `[1]`, "body"},
		"blank title":     {http.MethodPost, "/api/v1/tasks", `{"title":"  "}`, "title"},
		"null on update":  {http.MethodPatch, "/api/v1/tasks/00000000-0000-4000-8000-000000000000", `{"title":null}`, "title"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := do(t, newTestServer(t), tc.method, tc.path, tc.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422\nbody: %s", rec.Code, rec.Body.String())
			}
			body := decode(t, rec)
			fields, ok := body["errors"].(map[string]any)
			if body["error"] != "ValidationError" || !ok || len(fields) != 1 {
				t.Fatalf("body = %v, want ValidationError with one field", body)
			}
			if messages, ok := fields[tc.field].([]any); !ok || len(messages) == 0 {
				t.Errorf("errors = %v, want a message list under %q", fields, tc.field)
			}
		})
	}
}

func TestMalformedJSONIsBadRequestNotValidation(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodPost, "/api/v1/tasks", `{"title":`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for unparseable JSON", rec.Code)
	}
	if got := decode(t, rec)["error"]; got != "BadRequestError" {
		t.Errorf("error = %v, want BadRequestError", got)
	}
}

func TestUnknownRouteUsesTheErrorEnvelope(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/nope", "")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	body := decode(t, rec)
	if body["success"] != false || body["error"] != "NotFoundError" {
		t.Errorf("unmatched routes must use the standard envelope, got %v", body)
	}
}

func TestWrongMethodUsesTheErrorEnvelope(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodPut, "/api/v1/tasks", "")

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if got := decode(t, rec)["error"]; got != "MethodNotAllowedError" {
		t.Errorf("error = %v, want MethodNotAllowedError", got)
	}
}

// --- CRUD round trip ----------------------------------------------------

func TestTaskLifecycle(t *testing.T) {
	t.Parallel()
	handler := newTestServer(t)

	created := do(t, handler, http.MethodPost, "/api/v1/tasks",
		`{"title":"Ship it","priority":7,"status":"IN_PROGRESS"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201\nbody: %s", created.Code, created.Body.String())
	}
	task, ok := decode(t, created)["data"].(map[string]any)
	if !ok {
		t.Fatal("create response has no data object")
	}
	id, _ := task["id"].(string)
	if id == "" {
		t.Fatal("created task has no id")
	}
	if task["priority"] != float64(7) || task["status"] != "IN_PROGRESS" {
		t.Errorf("created task did not keep its input: %v", task)
	}

	got := do(t, handler, http.MethodGet, "/api/v1/tasks/"+id, "")
	if got.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", got.Code)
	}

	patched := do(t, handler, http.MethodPatch, "/api/v1/tasks/"+id, `{"status":"COMPLETED"}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200\nbody: %s", patched.Code, patched.Body.String())
	}
	updated, _ := decode(t, patched)["data"].(map[string]any)
	if updated["status"] != "COMPLETED" {
		t.Errorf("status = %v, want COMPLETED", updated["status"])
	}
	if updated["title"] != "Ship it" {
		t.Errorf("title = %v, want it untouched by a partial update", updated["title"])
	}

	deleted := do(t, handler, http.MethodDelete, "/api/v1/tasks/"+id, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", deleted.Code)
	}
	// A 204 carries no body per the portfolio contract.
	if deleted.Body.Len() != 0 {
		t.Errorf("204 response has a body: %s", deleted.Body.String())
	}

	if after := do(t, handler, http.MethodGet, "/api/v1/tasks/"+id, ""); after.Code != http.StatusNotFound {
		t.Errorf("status after delete = %d, want 404", after.Code)
	}
}

// --- System routes ------------------------------------------------------

func TestHealthEndpointsAreNotEnveloped(t *testing.T) {
	t.Parallel()
	handler := newTestServer(t)

	for _, path := range []string{"/health", "/health/live", "/health/ready"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			rec := do(t, handler, http.MethodGet, path, "")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 with no dependencies configured", rec.Code)
			}
			body := decode(t, rec)
			if body["status"] != "ok" {
				t.Errorf("status = %v, want ok", body["status"])
			}
			// Orchestrators parse these directly; wrapping would break them.
			if _, wrapped := body["success"]; wrapped {
				t.Error("health responses must not be wrapped in the success envelope")
			}
			// Shared portfolio contract: status + timestamp + version.
			if _, ok := body["timestamp"].(string); !ok {
				t.Errorf("timestamp = %v, want a string", body["timestamp"])
			}
			if _, ok := body["version"].(string); !ok {
				t.Errorf("version = %v, want a string", body["version"])
			}
		})
	}
}

// Liveness answers "is the process up". Probing dependencies here would let a
// database outage trigger container restarts, so it must report no checks.
func TestLivenessReportsNoDependencyChecks(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/health/live", "")
	body := decode(t, rec)

	if _, present := body["checks"]; present {
		t.Error("liveness must not run dependency checks")
	}
}

// /health and /health/ready must never disagree: reporting different statuses
// for the same failure was drift in an earlier template.
func TestHealthAndReadyAgree(t *testing.T) {
	t.Parallel()
	handler := newTestServer(t)

	overall := decode(t, do(t, handler, http.MethodGet, "/health", ""))
	ready := decode(t, do(t, handler, http.MethodGet, "/health/ready", ""))

	if overall["status"] != ready["status"] {
		t.Errorf("/health status = %v, /health/ready status = %v; must agree",
			overall["status"], ready["status"])
	}
}

func TestMetricsEndpointServesPrometheusText(t *testing.T) {
	t.Parallel()
	handler := newTestServer(t)

	// Generate one request so the counter has a sample.
	do(t, handler, http.MethodGet, "/api/v1/tasks", "")
	rec := do(t, handler, http.MethodGet, "/metrics", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"http_requests_total", "http_request_duration_seconds_bucket", "go_goroutines",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output is missing %q", want)
		}
	}
	// The route label must be the pattern, never a concrete id.
	if !strings.Contains(body, `route="/api/v1/tasks"`) {
		t.Errorf("expected a templated route label in:\n%s", body)
	}
}

func TestMetricsUseTheRoutePatternNotTheRawPath(t *testing.T) {
	t.Parallel()
	handler := newTestServer(t, tasks.Task{ID: "abc-123", Title: "A"})

	do(t, handler, http.MethodGet, "/api/v1/tasks/abc-123", "")
	body := do(t, handler, http.MethodGet, "/metrics", "").Body.String()

	if strings.Contains(body, "abc-123") {
		t.Error("a task id leaked into a metric label; that is unbounded cardinality")
	}
	if !strings.Contains(body, `route="/api/v1/tasks/:id"`) {
		t.Errorf("expected the :id route pattern in:\n%s", body)
	}
}

func TestOpenAPIDocumentsTheEnvelopeNotTheBarePayload(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/openapi.json", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var doc struct {
		OpenAPI string `json:"openapi"`
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}

	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Errorf("openapi = %q, want a 3.x document", doc.OpenAPI)
	}
	if len(doc.Servers) != 1 || doc.Servers[0].URL != "/" {
		t.Errorf("servers = %v, want a single same-origin server", doc.Servers)
	}
	for _, schema := range []string{"SuccessEnvelope", "ErrorEnvelope", "Task", "PaginatedTasks"} {
		if _, ok := doc.Components.Schemas[schema]; !ok {
			t.Errorf("components.schemas is missing %q", schema)
		}
	}

	// The 200 response must reference the envelope, not a bare Task.
	get, ok := doc.Paths["/api/v1/tasks/{id}"]["get"].(map[string]any)
	if !ok {
		t.Fatal("GET /api/v1/tasks/{id} is not documented")
	}
	rendered, err := json.Marshal(get)
	if err != nil {
		t.Fatalf("marshal operation: %v", err)
	}
	if !strings.Contains(string(rendered), "SuccessEnvelope") {
		t.Errorf("the 200 response does not reference SuccessEnvelope:\n%s", rendered)
	}
}

func TestDocsPageIsServed(t *testing.T) {
	t.Parallel()

	handler := newTestServer(t)
	rec := do(t, handler, http.MethodGet, "/docs", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "/openapi.json") {
		t.Error("the docs page does not reference the spec it renders")
	}
	if !strings.Contains(rec.Body.String(), "validatorUrl: null") {
		t.Error("expected Swagger UI to have the external validator disabled")
	}
	for _, path := range docsAssetPaths {
		if !strings.Contains(rec.Body.String(), path) {
			t.Errorf("the docs page does not reference %s", path)
		}
		asset := do(t, handler, http.MethodGet, path, "")
		if asset.Code != http.StatusOK || asset.Body.Len() == 0 {
			t.Errorf("%s: status = %d, body length = %d", path, asset.Code, asset.Body.Len())
		}
	}
}

var docsAssetPaths = []string{
	"/docs/favicon-16x16.png",
	"/docs/favicon-32x32.png",
	"/docs/swagger-ui-bundle.js",
	"/docs/swagger-ui-standalone-preset.js",
	"/docs/swagger-ui.css",
}

func TestDocsAreDisabledByConfig(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.App.DocsEnabled = false
	handler := server.New(cfg, server.Dependencies{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskRepository: newMemoryRepository(),
	})

	for _, path := range append([]string{"/docs", "/openapi.json"}, docsAssetPaths...) {
		if rec := do(t, handler, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 when DOCS_ENABLED is false", path, rec.Code)
		}
	}
}

func TestDocsHonorOpenAPIServerOverride(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.App.OpenAPIServer = "https://tasks.example.com:8443/gateway"
	handler := server.New(cfg, server.Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	spec := do(t, handler, http.MethodGet, "/openapi.json", "")
	if !strings.Contains(spec.Body.String(), cfg.App.OpenAPIServer) {
		t.Error("OpenAPI does not include the configured API server")
	}
	page := do(t, handler, http.MethodGet, "/docs", "")
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' https://tasks.example.com:8443;") {
		t.Errorf("docs Content-Security-Policy does not allow the configured API origin: %q", csp)
	}
}

func TestCreateTaskOpenAPIExamplesMatchResponses(t *testing.T) {
	t.Parallel()

	type content struct {
		Content map[string]struct {
			Example json.RawMessage `json:"example"`
		} `json:"content"`
	}
	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody content            `json:"requestBody"`
				Responses   map[string]content `json:"responses"`
			} `json:"post"`
		} `json:"paths"`
	}

	const path = "/api/v1/tasks"
	const mime = "application/json"
	handler := newTestServer(t)
	spec := do(t, handler, http.MethodGet, "/openapi.json", "")
	if err := json.Unmarshal(spec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	post := doc.Paths[path].Post
	created := do(t, handler, http.MethodPost, path, string(post.RequestBody.Content[mime].Example))
	if created.Code != http.StatusCreated {
		t.Fatalf("request example returned %d: %s", created.Code, created.Body.String())
	}
	var expected, actual httpx.SuccessEnvelope
	if err := json.Unmarshal(post.Responses["201"].Content[mime].Example, &expected); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(created.Body.Bytes(), &actual); err != nil {
		t.Fatal(err)
	}
	wantTask, wantOK := expected.Data.(map[string]any)
	gotTask, gotOK := actual.Data.(map[string]any)
	if !wantOK || !gotOK {
		t.Fatal("expected task data in the example and live envelopes")
	}
	for _, field := range []string{"title", "description", "status", "priority"} {
		if wantTask[field] != gotTask[field] {
			t.Errorf("example %s = %v, live = %v", field, wantTask[field], gotTask[field])
		}
	}
	if !expected.Success || expected.StatusCode != actual.StatusCode || expected.Method != actual.Method || expected.Path != actual.Path {
		t.Errorf("201 example does not match live envelope: %+v", expected)
	}

	rejected := do(t, handler, http.MethodPost, path, `{"title":"   "}`)
	var expectedError, actualError httpx.ErrorEnvelope
	if err := json.Unmarshal(post.Responses["422"].Content[mime].Example, &expectedError); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rejected.Body.Bytes(), &actualError); err != nil {
		t.Fatal(err)
	}
	expectedError.Timestamp = actualError.Timestamp
	expectedError.Meta = actualError.Meta
	if rejected.Code != http.StatusUnprocessableEntity || !reflect.DeepEqual(expectedError, actualError) {
		t.Errorf("422 example = %+v, live = %+v", expectedError, actualError)
	}
}

// --- Middleware ---------------------------------------------------------

func TestRequestIDIsGeneratedAndEchoed(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/health/live", "")

	if rec.Header().Get(middleware.RequestIDHeader) == "" {
		t.Error("no X-Request-ID on the response")
	}
}

func TestInboundRequestIDIsPreserved(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", http.NoBody)
	req.Header.Set(middleware.RequestIDHeader, "trace-from-upstream")
	rec := httptest.NewRecorder()
	newTestServer(t).ServeHTTP(rec, req)

	if got := rec.Header().Get(middleware.RequestIDHeader); got != "trace-from-upstream" {
		t.Errorf("X-Request-ID = %q, want the inbound value echoed back", got)
	}
	meta, _ := decode(t, rec)["meta"].(map[string]any)
	if meta["requestId"] != "trace-from-upstream" {
		t.Errorf("meta.requestId = %v, want the inbound value", meta["requestId"])
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/api/v1/tasks", "")

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	}
	for header, value := range want {
		if got := rec.Header().Get(header); got != value {
			t.Errorf("%s = %q, want %q", header, got, value)
		}
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("Content-Security-Policy is missing")
	}
	// HSTS over plaintext would pin browsers to a scheme the dev server does
	// not serve.
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS = %q, want it absent on a plaintext request", got)
	}
}

func TestCORSReflectsOnlyAllowedOrigins(t *testing.T) {
	t.Parallel()
	handler := newTestServer(t)

	t.Run("allowed origin is echoed", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", http.NoBody)
		req.Header.Set("Origin", "http://localhost:3000")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
			t.Errorf("Allow-Origin = %q, want the allowed origin", got)
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
			t.Error("Vary: Origin is missing; caches could cross origins")
		}
	})

	t.Run("unlisted origin gets no CORS headers", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", http.NoBody)
		req.Header.Set("Origin", "https://evil.example")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("Allow-Origin = %q, want empty for an unlisted origin", got)
		}
	})
}

func TestThrottleReturnsTheStandardEnvelopeAndHeaders(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.Throttle = config.Throttle{TTL: 60, Limit: 2}
	handler := server.New(cfg, server.Dependencies{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Limiter:        middleware.NewMemoryLimiter(),
		TaskRepository: newMemoryRepository(),
	})

	var last *httptest.ResponseRecorder
	for range 3 {
		last = do(t, handler, http.MethodGet, "/api/v1/tasks", "")
	}

	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 after exceeding the limit", last.Code)
	}
	if got := decode(t, last)["error"]; got != "RateLimitError" {
		t.Errorf("error = %v, want RateLimitError", got)
	}
	for _, header := range []string{"X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset", "Retry-After"} {
		if last.Header().Get(header) == "" {
			t.Errorf("%s is missing on the 429", header)
		}
	}
}

// Health and metrics are scraped continuously; throttling them would take the
// service out of a load balancer under load.
func TestThrottleExemptsOperationalRoutes(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.Throttle = config.Throttle{TTL: 60, Limit: 1}
	handler := server.New(cfg, server.Dependencies{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Limiter:        middleware.NewMemoryLimiter(),
		Metrics:        metrics.New(),
		TaskRepository: newMemoryRepository(),
	})

	for _, path := range []string{"/health", "/health/live", "/metrics"} {
		for range 5 {
			if rec := do(t, handler, http.MethodGet, path, ""); rec.Code == http.StatusTooManyRequests {
				t.Fatalf("%s was throttled; operational routes must stay reachable", path)
			}
		}
	}
}

// A limiter backend outage must degrade, not take the API down with it.
func TestThrottleFailsOpenWhenTheBackendErrors(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	handler := server.New(cfg, server.Dependencies{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Limiter:        brokenLimiter{},
		TaskRepository: newMemoryRepository(),
	})

	if rec := do(t, handler, http.MethodGet, "/api/v1/tasks", ""); rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200; a limiter outage must fail open", rec.Code)
	}
}

func TestRootReportsServiceInfo(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	data, ok := decode(t, rec)["data"].(map[string]any)
	if !ok {
		t.Fatal("root response has no data object")
	}
	if data["env"] != "test" || data["version"] != "1" {
		t.Errorf("service info = %v, want the configured env and version", data)
	}
}

type brokenLimiter struct{}

func (brokenLimiter) Allow(context.Context, string, int, time.Duration) (int, time.Time, error) {
	return 0, time.Time{}, context.DeadlineExceeded
}

func TestInboundRequestIDIsValidated(t *testing.T) {
	t.Parallel()

	handler := newTestServer(t)
	cases := map[string]bool{
		"trace-1.a_b":            true,
		strings.Repeat("a", 128): true,
		"bad id <script>":        false,
		strings.Repeat("a", 129): false,
		"line\nbreak":            false,
		"café":                   false,
	}
	for id, keep := range cases {
		req := httptest.NewRequest(http.MethodGet, "/health/live", http.NoBody)
		req.Header.Set(middleware.RequestIDHeader, id)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		got := rec.Header().Get(middleware.RequestIDHeader)
		if keep && got != id {
			t.Errorf("request id %q was replaced by %q", id, got)
		}
		if !keep && (got == id || got == "") {
			t.Errorf("request id %q must be replaced, got %q", id, got)
		}
	}
}

func TestOpenAPIDescribesTheClientContract(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(t), http.MethodGet, "/openapi.json", "")
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Required   []string                  `json:"required"`
				Properties map[string]map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("openapi.json is not JSON: %v", err)
	}

	task := doc.Components.Schemas["Task"]
	if len(task.Properties) != 7 || len(task.Required) != 7 {
		t.Errorf("Task has %d properties, %d required; want 7 and 7", len(task.Properties), len(task.Required))
	}
	if task.Properties["description"]["nullable"] != true {
		t.Error("Task description must be nullable")
	}
	errs := doc.Components.Schemas["ErrorEnvelope"].Properties["errors"]
	extra, _ := errs["additionalProperties"].(map[string]any)
	if extra["type"] != "array" {
		t.Errorf("errors must map each field to an array of messages, got %v", extra)
	}
}
