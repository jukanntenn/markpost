package v1

import (
	"net/http"

	"markpost/internal/web"

	"github.com/gin-gonic/gin"
)

const assetCacheControl = "public, max-age=31536000, immutable"

// StaticAsset serves the content-hashed, minified, embedded page assets. Each
// URL (/static/post.<hash>.css, /static/email.<hash>.js,
// /static/markpost.<hash>.svg) changes whenever its asset does, so the
// response is cacheable for one year as immutable.
func StaticAsset() gin.HandlerFunc {
	return func(c *gin.Context) {
		var contentType string
		var body []byte
		switch c.Param("filename") {
		case "post." + web.CSSHash + ".css":
			contentType, body = "text/css; charset=utf-8", web.CSSBytes()
		case "email." + web.JSHash + ".js":
			contentType, body = "text/javascript; charset=utf-8", web.JSBytes()
		case "markpost." + web.IconHash + ".svg":
			contentType, body = "image/svg+xml", web.IconBytes()
		default:
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", assetCacheControl)
		c.Data(http.StatusOK, contentType, body)
	}
}
