package tasks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	"github.com/teo-garcia/gin-template-monolith/internal/shared/httpx"
)

// Handler is the HTTP boundary for tasks.
//
// Handlers only translate: parse input, call the service, respond. Business
// rules live in the service, SQL lives in the repository, and error rendering
// lives in the error middleware.
type Handler struct {
	service *Service
}

// NewHandler builds a task handler.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register mounts the task routes under the API prefix group.
func (h *Handler) Register(group *gin.RouterGroup) {
	tasks := group.Group("/tasks")
	tasks.GET("", h.List)
	tasks.POST("", h.Create)
	tasks.GET("/:id", h.Get)
	tasks.PATCH("/:id", h.Update)
	tasks.DELETE("/:id", h.Delete)
}

// List handles GET /api/v1/tasks.
func (h *Handler) List(c *gin.Context) {
	page, err := queryInt(c, "page", DefaultPage, 1, math.MaxInt32)
	if err != nil {
		_ = c.Error(err)
		return
	}
	pageSize, err := queryInt(c, "pageSize", DefaultPageSize, 1, MaxPageSize)
	if err != nil {
		_ = c.Error(err)
		return
	}
	filter := ListFilter{Page: page, PageSize: pageSize}
	if raw := c.Query("status"); raw != "" {
		status := Status(raw)
		filter.Status = &status
	}
	if raw := c.Query("priority"); raw != "" {
		priority, err := strconv.Atoi(raw)
		if err != nil {
			_ = c.Error(httpx.NewValidationError("Invalid query parameters", map[string]string{
				"priority": "must be an integer",
			}))
			return
		}
		filter.Priority = &priority
	}

	items, total, err := h.service.List(c.Request.Context(), filter)
	if err != nil {
		_ = c.Error(err)
		return
	}

	filter.Normalize()
	httpx.OK(c, httpx.PaginatedResponse[Task]{
		Data: items,
		Meta: httpx.PaginationMeta{
			Total:    total,
			Page:     filter.Page,
			PageSize: filter.PageSize,
		},
	})
}

// Get handles GET /api/v1/tasks/:id.
func (h *Handler) Get(c *gin.Context) {
	task, err := h.service.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		_ = c.Error(err)
		return
	}
	httpx.OK(c, task)
}

// Create handles POST /api/v1/tasks.
func (h *Handler) Create(c *gin.Context) {
	var input CreateInput
	if err := decodeBody(c, &input); err != nil {
		_ = c.Error(err)
		return
	}

	task, err := h.service.Create(c.Request.Context(), input)
	if err != nil {
		_ = c.Error(err)
		return
	}
	httpx.Created(c, task)
}

// Update handles PATCH /api/v1/tasks/:id.
func (h *Handler) Update(c *gin.Context) {
	var input UpdateInput
	// Only the description may be cleared with null; the other fields are
	// required columns, so null is a validation error, not "unchanged".
	if err := decodeBody(c, &input, "title", "status", "priority"); err != nil {
		_ = c.Error(err)
		return
	}

	task, err := h.service.Update(c.Request.Context(), c.Param("id"), input)
	if err != nil {
		_ = c.Error(err)
		return
	}
	httpx.OK(c, task)
}

// Delete handles DELETE /api/v1/tasks/:id.
func (h *Handler) Delete(c *gin.Context) {
	if err := h.service.Delete(c.Request.Context(), c.Param("id")); err != nil {
		_ = c.Error(err)
		return
	}
	httpx.NoContent(c)
}

// maxBodyBytes caps a request body. A task is a few hundred bytes; anything
// near a megabyte is a mistake or an attack.
const maxBodyBytes = 1 << 20

// queryInt reads an integer query parameter within [minimum, maximum].
//
// An absent parameter yields the fallback. A malformed or out-of-range one is
// a 422: silently substituting a default hides client bugs.
func queryInt(c *gin.Context, name string, fallback, minimum, maximum int) (int, error) {
	raw := c.Query(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		return 0, httpx.NewValidationError("Invalid query parameters", map[string]string{
			name: fmt.Sprintf("must be an integer between %d and %d", minimum, maximum),
		})
	}
	return value, nil
}

// decodeBody reads one JSON object from the request into target and validates
// it against the struct's binding tags.
//
// Failure modes map to distinct statuses: a body that is not JSON at all is a
// 415, JSON that is syntactically broken is a 400, and well-formed JSON of the
// wrong shape (wrong types, unknown fields, rule violations) is a 422.
//
// Any name in nonNullable is rejected when the body sets it to null.
func decodeBody(c *gin.Context, target any, nonNullable ...string) error {
	if mediaType, _, err := mime.ParseMediaType(c.ContentType()); err != nil || mediaType != "application/json" {
		return httpx.NewUnsupportedMediaTypeError("Content-Type must be application/json")
	}

	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	if err != nil {
		return decodeError(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(target); err != nil {
		return decodeError(err)
	}
	// A second value after the object ("{} {}") is not a valid body either.
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return httpx.NewBadRequestError("Malformed request body")
	}

	if err := rejectNulls(raw, nonNullable); err != nil {
		return err
	}

	if err := binding.Validator.ValidateStruct(target); err != nil {
		return bindingError(err)
	}
	return nil
}

// rejectNulls reports a validation error for each named key the body sets to
// null. A pointer field cannot tell null from absent, so this reads the keys.
func rejectNulls(raw []byte, names []string) error {
	if len(names) == 0 {
		return nil
	}
	// The body already decoded into a struct, so it is an object.
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	fields := map[string]string{}
	for _, name := range names {
		if value, ok := keys[name]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			fields[name] = "must not be null"
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return httpx.NewValidationError("Validation failed", fields)
}

// decodeError classifies a JSON decoding failure.
func decodeError(err error) error {
	var (
		syntaxErr   *json.SyntaxError
		typeErr     *json.UnmarshalTypeError
		tooLargeErr *http.MaxBytesError
	)
	switch {
	case errors.As(err, &tooLargeErr):
		return httpx.NewPayloadTooLargeError("Request body is too large")
	case errors.As(err, &typeErr):
		field := typeErr.Field
		if field == "" {
			field = "body"
		}
		return httpx.NewValidationError("Validation failed", map[string]string{
			field: "must be of type " + jsonTypeName(typeErr.Type),
		})
	case errors.As(err, &syntaxErr), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return httpx.NewBadRequestError("Malformed request body")
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return httpx.NewValidationError("Validation failed", map[string]string{
			strings.Trim(field, `"`): "is not an allowed field",
		})
	}
	return httpx.NewBadRequestError("Malformed request body")
}

// jsonTypeName names the expected JSON type for a Go type in error messages.
func jsonTypeName(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return "a different type"
	}
	switch t.Kind() { //nolint:exhaustive // every other kind reads as "an object"
	case reflect.String:
		return "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice, reflect.Array:
		return "array"
	default:
		return "object"
	}
}

// bindingError turns a validator failure into a field-level validation error.
func bindingError(err error) error {
	var validationErrs validator.ValidationErrors
	if errors.As(err, &validationErrs) {
		fields := make(map[string]string, len(validationErrs))
		for _, fieldErr := range validationErrs {
			fields[jsonFieldName(fieldErr)] = describeRule(fieldErr)
		}
		return httpx.NewValidationError("Validation failed", fields)
	}
	return httpx.NewBadRequestError("Malformed request body")
}

// jsonFieldName prefers the struct's JSON name so the error keys match the
// field names the client actually sent.
func jsonFieldName(fieldErr validator.FieldError) string {
	if name := fieldErr.Field(); name != "" {
		return name
	}
	return fieldErr.StructField()
}

func describeRule(fieldErr validator.FieldError) string {
	switch fieldErr.Tag() {
	case "required":
		return "is required"
	case "min":
		return "must be at least " + fieldErr.Param()
	case "max":
		return "must be at most " + fieldErr.Param()
	case "oneof":
		return "must be one of " + fieldErr.Param()
	default:
		return "failed the " + fieldErr.Tag() + " rule"
	}
}
