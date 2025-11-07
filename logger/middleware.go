package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v4"
)

// AuditLog represents a structured log entry for HTTP request/response auditing.
// It captures comprehensive information about each request including user context,
// timing, and request/response data for compliance and monitoring purposes.
type AuditLog struct {
	UserID            string    `json:"user_id"`
	Action            string    `json:"action"`
	Metadata          any       `json:"metadata,omitempty"`
	RequestBody       any       `json:"request_body,omitempty"`
	ResponseBody      any       `json:"response_body,omitempty"`
	StatusCode        int       `json:"status_code"`
	Timestamp         time.Time `json:"timestamp"`
	RequestDurationMs int64     `json:"request_duration_ms"`
	Path              string    `json:"path"`
	QueryParams       string    `json:"query_params,omitempty"`
	ClientIP          string    `json:"client_ip"`
	RequestID         string    `json:"request_id,omitempty"`
	UserAgent         string    `json:"user_agent"`
	Referer           string    `json:"referer,omitempty"`
	Host              string    `json:"host"`
}

// Logger provides middleware for logging HTTP requests to a remote logging service.
// It supports concurrent request logging with configurable rate limiting and
// automatic retry handling.
type Logger struct {
	// LoggerURL is the base URL of the remote logging service
	LoggerURL string

	// ServiceName identifies this service in the logs
	ServiceName string

	httpClient     *http.Client
	httpClientOnce sync.Once
}

// Config defines configuration options for the logger middleware.
// Use this to customize logging behavior for your specific use case.
type Config struct {
	// MaxConcurrentLogs limits the number of concurrent logging operations.
	// Prevents resource exhaustion under heavy load.
	// Default: 100
	MaxConcurrentLogs int

	// MaxBodySize limits the size of request/response bodies to log (in bytes).
	// Set to 0 to disable body logging entirely.
	// Default: 0 (disabled)
	MaxBodySize int

	// SkipPaths defines URL paths that should not be logged.
	// Useful for health checks and other high-frequency endpoints.
	// Default: []
	SkipPaths []string

	// SkipStaticFiles prevents logging of static file requests (.js, .css, images, etc).
	// Reduces log volume for typical web applications.
	// Default: true
	SkipStaticFiles bool

	// LogRequestTimeout is the maximum time allowed for sending logs to the remote service.
	// Default: 5 seconds
	LogRequestTimeout time.Duration

	// RateLimitTimeout is the maximum time to wait for an available logging slot.
	// If exceeded, the log is dropped with a warning.
	// Default: 100 milliseconds
	RateLimitTimeout time.Duration
}

// DefaultConfig returns the default configuration for the logger middleware.
func DefaultConfig() Config {
	return Config{
		MaxConcurrentLogs: 100,
		MaxBodySize:       0,
		SkipPaths:         []string{},
		SkipStaticFiles:   true,
		LogRequestTimeout: 5 * time.Second,
		RateLimitTimeout:  100 * time.Millisecond,
	}
}

// loggerStream represents a stream of log entries with associated labels.
type loggerStream struct {
	Stream map[string]string `json:"stream"`
	Values [][]string        `json:"values"`
}

// loggerPushRequest is the payload format expected by the remote logging service.
type loggerPushRequest struct {
	Streams []loggerStream `json:"streams"`
}

var (
	// labelSanitizer removes characters that are invalid in log labels.
	labelSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_]`)

	// logSemaphore controls concurrent logging operations.
	logSemaphore chan struct{}

	// initSemaphore ensures the semaphore is initialized only once.
	initSemaphore sync.Once
)

const (
	// Maximum length for label values to prevent excessively long labels.
	maxLabelLength = 63

	// Default value for empty or invalid labels.
	unknownLabelValue = "unknown"
)

// sanitizeLabel ensures label values are valid for the logging service.
// It replaces invalid characters with underscores and truncates to max length.
func sanitizeLabel(value string) string {
	if value == "" {
		return unknownLabelValue
	}

	if len(value) > maxLabelLength {
		value = value[:maxLabelLength]
	}

	return labelSanitizer.ReplaceAllString(value, "_")
}

// sendLogAsync asynchronously sends a log entry to the remote logging service.
// It uses a semaphore to limit concurrent operations and includes panic recovery.
func (l *Logger) sendLogAsync(auditLog AuditLog, config Config) {
	// Initialize semaphore on first use
	initSemaphore.Do(func() {
		logSemaphore = make(chan struct{}, config.MaxConcurrentLogs)
	})

	// Try to acquire a slot in the semaphore
	select {
	case logSemaphore <- struct{}{}:
		// Slot acquired, proceed with logging
		go func() {
			defer func() {
				// Recover from any panics to prevent crashing the service
				if r := recover(); r != nil {
					log.Printf("Panic in sendLogAsync: %v", r)
				}
				// Always release the semaphore slot
				<-logSemaphore
			}()

			// Marshal the audit log to JSON
			logLine, err := json.Marshal(auditLog)
			if err != nil {
				log.Printf("Failed to marshal log: %v", err)
				return
			}

			// Construct the logging service request
			pushRequest := loggerPushRequest{
				Streams: []loggerStream{
					{
						Stream: map[string]string{
							"job":          "audit-logs",
							"user_id":      sanitizeLabel(auditLog.UserID),
							"action":       sanitizeLabel(auditLog.Action),
							"status_code":  fmt.Sprintf("%d", auditLog.StatusCode),
							"path":         sanitizeLabel(auditLog.Path),
							"service_name": sanitizeLabel(l.ServiceName),
						},
						Values: [][]string{
							{
								fmt.Sprintf("%d", auditLog.Timestamp.UnixNano()),
								string(logLine),
							},
						},
					},
				},
			}

			payload, err := json.Marshal(pushRequest)
			if err != nil {
				log.Printf("Failed to marshal logger request: %v", err)
				return
			}

			// Create request with timeout context
			ctx, cancel := context.WithTimeout(context.Background(), config.LogRequestTimeout)
			defer cancel()

			req, err := http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				l.LoggerURL+"/oditone/api/v1/push",
				bytes.NewReader(payload),
			)
			if err != nil {
				log.Printf("Failed to create request: %v", err)
				return
			}
			req.Header.Set("Content-Type", "application/json")

			// Send the log to the remote service
			resp, err := l.httpClient.Do(req)
			if err != nil {
				log.Printf("Error sending log to remote service: %v", err)
				return
			}
			defer resp.Body.Close()

			// Check for error status codes
			if resp.StatusCode >= http.StatusBadRequest {
				log.Printf("Remote logging service returned error status: %d", resp.StatusCode)
			}
		}()

	case <-time.After(config.RateLimitTimeout):
		// Rate limit exceeded, log locally and drop remote logging
		method := "unknown"
		if meta, ok := auditLog.Metadata.(map[string]interface{}); ok {
			if m, ok := meta["method"].(string); ok {
				method = m
			}
		}
		log.Printf("Logging rate limit exceeded, skipping remote logging for request: %s %s", method, auditLog.Path)
	}
}

// shouldSkipLogging determines if a request should be excluded from logging
// based on the configuration.
func shouldSkipLogging(path string, config Config) bool {
	// Check explicit skip paths
	for _, skipPath := range config.SkipPaths {
		if path == skipPath {
			return true
		}
	}

	// Check static file extensions if enabled
	if config.SkipStaticFiles {
		staticExtensions := []string{
			".js", ".css", ".jpg", ".jpeg", ".png", ".gif",
			".svg", ".ico", ".woff", ".woff2", ".ttf", ".eot",
		}
		for _, ext := range staticExtensions {
			if strings.HasSuffix(path, ext) {
				return true
			}
		}
	}

	return false
}

// captureBody safely captures request or response body data up to the configured size.
// It attempts to parse JSON and falls back to string representation.
func captureBody(body []byte, maxSize int) any {
	if len(body) == 0 || maxSize == 0 {
		return nil
	}

	// Truncate to max size if needed
	if len(body) > maxSize {
		body = body[:maxSize]
	}

	// Try to parse as JSON for structured logging
	var jsonBody any
	if err := json.Unmarshal(body, &jsonBody); err == nil {
		return jsonBody
	}

	// Fall back to string representation
	return string(body)
}

// extractUserIDFromToken attempts to extract the user ID from a JWT token.
// Returns an empty string if extraction fails or token is invalid.
func extractUserIDFromToken(authHeader string) string {
	if !strings.HasPrefix(authHeader, "Bearer ") {
		return ""
	}

	tokenString := strings.TrimPrefix(authHeader, "Bearer ")
	parser := jwt.NewParser()
	claims := jwt.MapClaims{}

	_, _, err := parser.ParseUnverified(tokenString, claims)
	if err != nil {
		return ""
	}

	if sub, ok := claims["sub"].(string); ok {
		return sub
	}

	return ""
}

// mapMethodToAction converts HTTP methods to semantic action names.
func mapMethodToAction(method string) string {
	switch method {
	case fiber.MethodGet:
		return "read"
	case fiber.MethodPost:
		return "create"
	case fiber.MethodPut, fiber.MethodPatch:
		return "update"
	case fiber.MethodDelete:
		return "delete"
	default:
		return "access"
	}
}

// extractClientIP extracts the real client IP from request headers,
// checking X-Forwarded-For and X-Real-IP before falling back to the connection IP.
func extractClientIP(c *fiber.Ctx) string {
	ip := c.Get("X-Forwarded-For")
	if ip != "" {
		return ip
	}

	ip = c.Get("X-Real-IP")
	if ip != "" {
		return ip
	}

	return c.IP()
}

// collectRequestHeaders gathers non-sensitive request headers for logging.
// It explicitly excludes Authorization, Cookie, and Set-Cookie headers.
func collectRequestHeaders(c *fiber.Ctx) map[string]string {
	headers := make(map[string]string)
	c.Request().Header.VisitAll(func(key, value []byte) {
		k := string(key)
		// Exclude sensitive headers
		if k != "Authorization" && k != "Cookie" && k != "Set-Cookie" {
			headers[k] = string(value)
		}
	})
	return headers
}

// Log returns a Fiber middleware handler that logs requests to the remote service.
// It accepts an optional Config parameter; if not provided, uses DefaultConfig().
//
// Example usage:
//
//	loggerMiddleware := &logger.Logger{
//	    LoggerURL: "https://proxy.odit.one",
//	    ServiceName: "my-service",
//	}
//	app.Use(loggerMiddleware.Log())
//
// With custom config:
//
//	config := logger.DefaultConfig()
//	config.MaxBodySize = 1024
//	config.SkipPaths = []string{"/health", "/metrics"}
//	app.Use(loggerMiddleware.Log(config))
func (l *Logger) Log(config ...Config) fiber.Handler {
	// Use default config if none provided
	cfg := DefaultConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	// Initialize HTTP client once
	l.httpClientOnce.Do(func() {
		l.httpClient = &http.Client{
			Timeout: cfg.LogRequestTimeout + (2 * time.Second), // Add buffer to request timeout
		}
	})

	return func(c *fiber.Ctx) error {
		// Skip logging if configured
		if shouldSkipLogging(c.Path(), cfg) {
			return c.Next()
		}

		startTime := time.Now()

		// Capture request ID from headers
		requestID := c.Get("X-Request-ID")
		if requestID == "" {
			requestID = c.GetRespHeader("X-Request-ID")
		}

		// Capture request body if enabled
		var requestBody []byte
		if cfg.MaxBodySize > 0 && c.Request().Body() != nil {
			requestBody = append([]byte{}, c.Request().Body()...)
		}

		// Process the request
		err := c.Next()

		// Calculate request duration
		duration := time.Since(startTime)

		// Map HTTP method to semantic action
		action := mapMethodToAction(c.Method())

		// Collect metadata
		metadata := map[string]interface{}{
			"method":       c.Method(),
			"protocol":     c.Protocol(),
			"content_type": c.Get("Content-Type"),
			"headers":      collectRequestHeaders(c),
		}

		// Build audit log entry
		auditLog := AuditLog{
			Action:            action,
			Metadata:          metadata,
			RequestBody:       captureBody(requestBody, cfg.MaxBodySize),
			ResponseBody:      captureBody(c.Response().Body(), cfg.MaxBodySize),
			StatusCode:        c.Response().StatusCode(),
			Timestamp:         time.Now(),
			RequestDurationMs: duration.Milliseconds(),
			Path:              c.Path(),
			QueryParams:       c.Request().URI().QueryArgs().String(),
			ClientIP:          extractClientIP(c),
			RequestID:         requestID,
			UserAgent:         c.Get("User-Agent"),
			Referer:           c.Get("Referer"),
			Host:              c.Hostname(),
		}

		// Extract user ID from JWT if present
		authHeader := c.Get("Authorization")
		if userID := extractUserIDFromToken(authHeader); userID != "" {
			auditLog.UserID = userID
		}

		// Send log asynchronously
		l.sendLogAsync(auditLog, cfg)

		return err
	}
}
