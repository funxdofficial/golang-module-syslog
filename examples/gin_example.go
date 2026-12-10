//go:build gin_example
// +build gin_example

package main

import (
	"context"

	"github.com/funxdofficial/golang-module-syslog/logger"
	"github.com/gin-gonic/gin"
)

var log *logger.Logger

func init() {
	config := &logger.LoggerConfig{
		LogFile: "app.log",
		Type:    logger.LogTypeAll, // Console + File
	}
	var err error
	log, err = logger.StartLogger(config)
	if err != nil {
		panic(err)
	}
}

// GinRequestInfo implements HTTPRequestInfo for Gin framework
type GinRequestInfo struct {
	c *gin.Context
}

func (r *GinRequestInfo) Method() string {
	return r.c.Request.Method
}

func (r *GinRequestInfo) Path() string {
	return r.c.Request.URL.Path
}

func (r *GinRequestInfo) Body() string {
	// Gin sudah handle body reading
	return ""
}

func (r *GinRequestInfo) Context() context.Context {
	return r.c.Request.Context()
}

// GinMiddleware untuk Gin framework
func GinMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Create request info
		reqInfo := &GinRequestInfo{c: c}

		// Start logging
		config := logger.StartConfig{
			ServiceName: "gin-service",
			// Method dan Endpoint otomatis dari request
		}
		ctx := log.StartFromHTTPRequestInfo(reqInfo, config)

		// Update context
		c.Request = c.Request.WithContext(ctx)

		// Process request
		c.Next()

		// Stop logging (aturan status -> level sama dengan StandardHTTPMiddleware)
		level := logger.LevelFromStatusCode(c.Writer.Status())

		log.Stop(ctx, level, "Request completed", "")
	}
}

func main() {
	defer log.Close()

	// Recovery di DALAM middleware logger: panic jadi 500 lalu kembali normal, sehingga STOP tetap tercatat.
	// (gin.Default() memasang Recovery paling luar, jadi STOP terlewat saat handler panic.)
	r := gin.New()
	r.Use(GinMiddleware(), gin.Recovery())

	r.GET("/users", func(c *gin.Context) {
		log.InfoCtx(c.Request.Context(), "Getting users")
		c.JSON(200, gin.H{"users": []string{"user1", "user2"}})
	})

	r.POST("/users", func(c *gin.Context) {
		log.InfoCtx(c.Request.Context(), "Creating user")
		c.JSON(201, gin.H{"message": "User created"})
	})

	// Error start (mis. port sudah dipakai) dicatat; tanpa ini program keluar diam-diam.
	if err := r.Run(":8080"); err != nil {
		log.Error("server stopped: %v", err)
	}
}
