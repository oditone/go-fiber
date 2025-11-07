# go-fiber

Production-ready logging middleware for Fiber applications that sends structured audit logs to a remote logging service.

## Features

- **Async Logging**: Non-blocking log transmission with configurable concurrency limits
- **Rate Limiting**: Built-in semaphore to prevent resource exhaustion
- **JWT User Extraction**: Automatic user ID extraction from Bearer tokens
- **Flexible Configuration**: Customize body logging, skip paths, timeouts, and more
- **Static File Filtering**: Automatically skip logging for static assets
- **Panic Recovery**: Graceful error handling to prevent service disruption
- **Request/Response Capture**: Optional body logging with size limits
- **Rich Metadata**: Captures IP, headers, timing, and more

## Installation

```bash
go get github.com/oditone/go-fiber
```

## Quick Start

### Basic Usage

```go
package main

import (
    "github.com/gofiber/fiber/v2"
    "github.com/oditone/go-fiber/logger"
)

func main() {
    app := fiber.New()

    // Initialize logger middleware
    loggerMiddleware := &logger.Logger{
        LoggerURL:   "https://proxy.odit.one",
        ServiceName: "my-service",
    }

    // Use middleware with default configuration
    app.Use(loggerMiddleware.Log())

    app.Get("/", func(c *fiber.Ctx) error {
        return c.SendString("Hello, World!")
    })

    app.Listen(":3000")
}
```

### Custom Configuration

```go
// Create custom configuration
config := logger.DefaultConfig()
config.MaxBodySize = 1024              // Log first 1KB of request/response bodies
config.SkipPaths = []string{"/health", "/metrics"} // Don't log health checks
config.MaxConcurrentLogs = 200         // Allow more concurrent log operations
config.LogRequestTimeout = 10 * time.Second // Increase timeout

// Use middleware with custom config
app.Use(loggerMiddleware.Log(config))
```

## Configuration Options

### Logger Struct

| Field | Type | Description |
|-------|------|-------------|
| `LoggerURL` | `string` | **Required**. Base URL of the remote logging service |
| `ServiceName` | `string` | **Required**. Identifies your service in logs |

### Config Struct

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `MaxConcurrentLogs` | `int` | `100` | Maximum concurrent logging operations |
| `MaxBodySize` | `int` | `0` | Max bytes of request/response body to log (0 = disabled) |
| `SkipPaths` | `[]string` | `[]` | URL paths to exclude from logging |
| `SkipStaticFiles` | `bool` | `true` | Skip logging static files (.js, .css, images, etc.) |
| `LogRequestTimeout` | `time.Duration` | `5s` | Timeout for sending logs to remote service |
| `RateLimitTimeout` | `time.Duration` | `100ms` | Max wait time for logging slot before dropping |

## Logged Data

Each request generates an `AuditLog` entry containing:

```go
{
  "user_id": "extracted-from-jwt",
  "action": "read|create|update|delete|access",
  "status_code": 200,
  "timestamp": "2025-11-07T10:30:00Z",
  "request_duration_ms": 42,
  "path": "/api/users",
  "query_params": "limit=10&offset=0",
  "client_ip": "192.168.1.1",
  "request_id": "req-123",
  "user_agent": "Mozilla/5.0...",
  "referer": "https://example.com",
  "host": "api.example.com",
  "metadata": {
    "method": "GET",
    "protocol": "HTTP/1.1",
    "content_type": "application/json",
    "headers": {...}
  },
  "request_body": {...},   // if MaxBodySize > 0
  "response_body": {...}   // if MaxBodySize > 0
}
```

## Advanced Examples

### Skip Health Checks and Metrics

```go
config := logger.DefaultConfig()
config.SkipPaths = []string{
    "/health",
    "/healthz",
    "/metrics",
    "/ready",
}
app.Use(loggerMiddleware.Log(config))
```

### Enable Request/Response Body Logging

```go
config := logger.DefaultConfig()
config.MaxBodySize = 4096  // Log first 4KB
app.Use(loggerMiddleware.Log(config))
```

### High-Traffic Service Configuration

```go
config := logger.DefaultConfig()
config.MaxConcurrentLogs = 500         // Allow more concurrent operations
config.RateLimitTimeout = 50 * time.Millisecond // Drop faster under load
config.LogRequestTimeout = 3 * time.Second      // Shorter timeout
config.MaxBodySize = 0                 // Disable body logging
app.Use(loggerMiddleware.Log(config))
```

### Multiple Middleware Instances

```go
// Different configs for different route groups
apiLogger := &logger.Logger{
    LoggerURL:   "https://proxy.odit.one",
    ServiceName: "api-service",
}

adminLogger := &logger.Logger{
    LoggerURL:   "https://proxy.odit.one",
    ServiceName: "admin-service",
}

apiConfig := logger.DefaultConfig()
apiConfig.MaxBodySize = 1024

adminConfig := logger.DefaultConfig()
adminConfig.MaxBodySize = 4096

api := app.Group("/api")
api.Use(apiLogger.Log(apiConfig))

admin := app.Group("/admin")
admin.Use(adminLogger.Log(adminConfig))
```

## How It Works

1. **Request Capture**: Middleware captures request details before passing to handlers
2. **Handler Execution**: Your route handler processes the request normally
3. **Response Capture**: Middleware captures response details after handler completes
4. **Async Logging**: Log is sent to remote service asynchronously (non-blocking)
5. **Semaphore Control**: Rate limiting prevents overwhelming the logging service
6. **Graceful Degradation**: If rate limit is hit, logs locally and continues

## User ID Extraction

The middleware automatically extracts user IDs from JWT tokens in the `Authorization` header:

```
Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...
```

It looks for the `sub` (subject) claim in the JWT payload. No verification is performed as this is for logging purposes only.

## Error Handling

- Panics in logging goroutines are recovered and logged
- Network errors are logged but don't affect request processing
- Rate limit exceeded: drops remote logging with local warning
- All logging is non-blocking to ensure service availability

## Best Practices

1. **Production Environments**: Use conservative `MaxBodySize` to avoid logging sensitive data
2. **Health Checks**: Always skip health check endpoints to reduce log noise
3. **Rate Limiting**: Tune `MaxConcurrentLogs` based on your traffic patterns
4. **Service Names**: Use descriptive, unique names for each service
5. **Monitoring**: Watch for rate limit warnings in your application logs

## Security Considerations

- **Sensitive Headers**: `Authorization`, `Cookie`, and `Set-Cookie` are never logged
- **Body Logging**: Disabled by default; enable only for non-sensitive endpoints
- **JWT Parsing**: Uses unverified parsing for user ID extraction (logging only)
- **Size Limits**: Always set `MaxBodySize` to prevent logging large payloads

## Requirements

- Go 1.21 or higher
- Fiber v2.x
- golang-jwt/jwt v4.x

## License

MIT LICENSE

## Support

For issues and questions, please file an issue on GitHub.
