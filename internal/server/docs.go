package server

import (
	"github.com/gin-gonic/gin"
	"github.com/swaggest/swgui"
	"github.com/swaggest/swgui/v5emb"
)

var docsAssets = []string{
	"/docs/favicon-16x16.png",
	"/docs/favicon-32x32.png",
	"/docs/swagger-ui-bundle.js",
	"/docs/swagger-ui-standalone-preset.js",
	"/docs/swagger-ui.css",
}

func registerDocsUI(engine *gin.Engine, title string) {
	ui := v5emb.NewHandlerWithConfig(swgui.Config{
		Title:       title,
		SwaggerJSON: "/openapi.json",
		BasePath:    "/docs",
		AppendHead:  `<meta name="viewport" content="width=device-width, initial-scale=1">`,
		SettingsUI: map[string]string{
			"defaultModelsExpandDepth": "1",
			"validatorUrl":             "null",
		},
	})
	handler := gin.WrapH(ui)
	engine.GET("/docs", handler)
	for _, asset := range docsAssets {
		engine.GET(asset, handler)
	}
}
