//go:build embed

package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	htmlpkg "html"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

const (
	// NonceHTMLPlaceholder is the placeholder for nonce in HTML script tags
	NonceHTMLPlaceholder = "__CSP_NONCE_VALUE__"
)

const nonLandingCacheKey = "" // all non-landing SPA routes share one rendered cache entry

//go:embed all:dist
var frontendFS embed.FS

var (
	embeddedLandingOnce sync.Once
	embeddedLandingMap  map[string]LandingPage
	embeddedLandingList []LandingPage
)

func loadEmbeddedLanding() {
	embeddedLandingOnce.Do(func() {
		distFS, err := fs.Sub(frontendFS, "dist")
		if err != nil {
			return
		}
		m, list, err := LoadLandingPages(distFS)
		if err != nil {
			log.Printf("seo: no embedded landing pages: %v", err)
			return
		}
		embeddedLandingMap, embeddedLandingList = m, list
	})
}

// LandingPages returns the embedded SEO landing pages in JSON order (nil if absent).
func LandingPages() []LandingPage {
	loadEmbeddedLanding()
	return embeddedLandingList
}

// PublicSettingsProvider is an interface to fetch public settings
type PublicSettingsProvider interface {
	GetPublicSettingsForInjection(ctx context.Context) (any, error)
}

// FrontendServer serves the embedded frontend with settings injection
type FrontendServer struct {
	distFS      fs.FS
	fileServer  http.Handler
	baseHTML    []byte
	cache       *HTMLCache
	settings    PublicSettingsProvider
	overrideDir string // local file override directory
	landing     map[string]LandingPage
	landingList []LandingPage // landing pages in JSON order (related-link order)
	// homeDescription is index.html's <meta name="description">, reused as the
	// homepage og:description instead of the (usually terse) site subtitle.
	homeDescription string

	// overrideDirExists/overrideDirCheckedAt 缓存"覆盖目录本身是否存在"这一判断，避免绝大多数
	// 从未配置本地覆盖文件的部署里，每个静态资源请求都对 overrideDir 做一次真实的磁盘 os.Stat。
	// 目录一旦存在就会持续存在（管理员放置覆盖文件的前置条件），所以只需按周期重新探测，
	// 不需要写侧主动失效。
	overrideDirExists    atomic.Bool
	overrideDirCheckedAt atomic.Int64 // unix nano，0 表示尚未探测过
}

// overrideDirExistenceCheckInterval 控制 overrideDirAvailable 的重新探测间隔。
const overrideDirExistenceCheckInterval = 10 * time.Second

// NewFrontendServer creates a new frontend server with settings injection
func NewFrontendServer(settingsProvider PublicSettingsProvider) (*FrontendServer, error) {
	distFS, err := fs.Sub(frontendFS, "dist")
	if err != nil {
		return nil, err
	}

	// Read base HTML once
	file, err := distFS.Open("index.html")
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	baseHTML, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}

	cache := NewHTMLCache()
	cache.SetBaseHTML(baseHTML)

	loadEmbeddedLanding()

	return &FrontendServer{
		distFS:          distFS,
		fileServer:      http.FileServer(http.FS(distFS)),
		baseHTML:        baseHTML,
		cache:           cache,
		settings:        settingsProvider,
		overrideDir:     filepath.Join("data", "public"),
		landing:         embeddedLandingMap,
		landingList:     embeddedLandingList,
		homeDescription: metaDescription(baseHTML),
	}, nil
}

// InvalidateCache invalidates the HTML cache (call when settings change)
func (s *FrontendServer) InvalidateCache() {
	if s != nil && s.cache != nil {
		s.cache.Invalidate()
	}
}

// Middleware returns the Gin middleware handler
func (s *FrontendServer) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path

		// Skip API routes
		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		// For index.html, always serve with injected settings
		if cleanPath == "index.html" {
			s.serveIndexHTMLForPath(c, path)
			return
		}

		// Try local override first
		if s.tryServeOverride(c, cleanPath) {
			return
		}

		// Missing embedded files: return 404 + no-store for /assets/* so version
		// transitions never serve or cache index.html as a JS/CSS bundle.
		if !s.fileExists(cleanPath) {
			if isEmbeddedAssetPath(cleanPath) {
				serveMissingAsset(c)
				return
			}
			s.serveIndexHTMLForPath(c, path)
			return
		}

		// Serve static files normally (hashed assets get long-lived cache headers)
		applyStaticAssetCacheHeaders(c.Writer.Header(), cleanPath)
		s.fileServer.ServeHTTP(c.Writer, c.Request)
		c.Abort()
	}
}

func (s *FrontendServer) fileExists(path string) bool {
	file, err := s.distFS.Open(path)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

// overrideDirAvailable 判断覆盖目录是否存在，结果按 overrideDirExistenceCheckInterval
// 缓存。绝大多数部署从未在 data/public 放过覆盖文件，这样每个静态资源请求就不用再为一个
// 注定 ENOENT 的路径多付一次真实的磁盘 os.Stat。
func (s *FrontendServer) overrideDirAvailable() bool {
	if s.overrideDir == "" {
		return false
	}
	now := time.Now().UnixNano()
	if last := s.overrideDirCheckedAt.Load(); last != 0 && now-last < int64(overrideDirExistenceCheckInterval) {
		return s.overrideDirExists.Load()
	}
	info, err := os.Stat(s.overrideDir)
	exists := err == nil && info.IsDir()
	s.overrideDirExists.Store(exists)
	s.overrideDirCheckedAt.Store(now)
	return exists
}

// tryServeOverride checks if a local override file exists and serves it.
// Files in overrideDir take precedence over embedded files.
func (s *FrontendServer) tryServeOverride(c *gin.Context, cleanPath string) bool {
	if !s.overrideDirAvailable() {
		return false
	}
	filePath := filepath.Join(s.overrideDir, filepath.Clean("/"+cleanPath))
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return false
	}
	c.File(filePath)
	c.Abort()
	return true
}

func (s *FrontendServer) serveIndexHTMLForPath(c *gin.Context, routePath string) {
	nonce := middleware.GetNonceFromContext(c)

	cacheKey := nonLandingCacheKey
	if _, ok := s.landing[routePath]; ok {
		cacheKey = routePath
	}

	if cached := s.cache.Get(cacheKey); cached != nil {
		content := replaceNoncePlaceholder(cached.Content, nonce)
		applyHTMLNoCacheHeaders(c.Writer.Header())
		c.Data(http.StatusOK, "text/html; charset=utf-8", content)
		c.Abort()
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	settings, err := s.settings.GetPublicSettingsForInjection(ctx)
	if err != nil {
		// Fallback: serve without injection
		applyHTMLNoCacheHeaders(c.Writer.Header())
		c.Data(http.StatusOK, "text/html; charset=utf-8", s.baseHTML)
		c.Abort()
		return
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		// Fallback: serve without injection
		applyHTMLNoCacheHeaders(c.Writer.Header())
		c.Data(http.StatusOK, "text/html; charset=utf-8", s.baseHTML)
		c.Abort()
		return
	}

	rendered := s.injectForPath(routePath, settingsJSON)
	s.cache.Set(cacheKey, rendered, settingsJSON)

	content := replaceNoncePlaceholder(rendered, nonce)
	applyHTMLNoCacheHeaders(c.Writer.Header())
	c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	c.Abort()
}

func (s *FrontendServer) injectForPath(routePath string, settingsJSON []byte) []byte {
	settingsJSON = externalizeSiteLogo(settingsJSON)
	configScript := []byte(`<script nonce="` + NonceHTMLPlaceholder + `">window.__APP_CONFIG__=` + string(settingsJSON) + `;</script>`)

	var cfg struct {
		SiteName     string `json:"site_name"`
		SiteSubtitle string `json:"site_subtitle"`
		SiteLogo     string `json:"site_logo"`
		FrontendURL  string `json:"frontend_url"`
	}
	_ = json.Unmarshal(settingsJSON, &cfg)

	page, isLanding := s.landing[routePath]

	var headInject []byte
	if isLanding {
		site := LandingSite{Name: cfg.SiteName, BaseURL: cfg.FrontendURL, Logo: cfg.SiteLogo}
		headInject = BuildLandingHead(page, site, HreflangLinksFor(page, s.landing, cfg.FrontendURL))
	} else {
		homeTitle := htmlpkg.UnescapeString(currentTitle(s.baseHTML))
		if cfg.SiteName == "" || !strings.Contains(homeTitle, cfg.SiteName) {
			homeTitle = "" // a generic static title; let BuildSEOHead derive one from the site name
		}
		headInject = BuildSEOHead(SEOInput{
			SiteName:     cfg.SiteName,
			SiteSubtitle: cfg.SiteSubtitle,
			Title:        homeTitle,
			Description:  s.homeDescription,
			BaseURL:      cfg.FrontendURL,
			Logo:         cfg.SiteLogo,
			Lang:         "zh-CN",
		})
	}

	// Seed the SPA so it renders the landing content without a fetch/flash.
	if isLanding {
		if pageJSON, err := json.Marshal(page); err == nil {
			headInject = append(headInject, []byte(`<script nonce="`+NonceHTMLPlaceholder+`">window.__SEO_PAGE__=`+string(pageJSON)+`;</script>`)...)
		} else {
			log.Printf("seo: marshal __SEO_PAGE__ for %q: %v", routePath, err)
		}
	}

	headClose := []byte("</head>")
	inject := append(headInject, configScript...)
	base := s.baseHTML
	if isLanding {
		// Drop the homepage FAQPage baked into index.html; the landing page
		// injects its own page-specific FAQPage via BuildLandingHead, and two
		// FAQPage entities (one not matching visible content) hurt rich results.
		base = removeStaticHomeFAQ(base)
	}
	result := bytes.Replace(base, headClose, append(inject, headClose...), 1)

	if isLanding {
		result = setTitle(result, page.Title)
		result = setMetaDescription(result, page.Description)
		result = setHtmlLang(result, langOf(page))
		// The landing body below is the no-JS content; the generic homepage
		// <noscript> would add a second, possibly wrong-language <h1>.
		result = removeNoscript(result)
		body := RenderLandingBody(page, LandingLinksFor(page, s.landingList, s.landing))
		appDiv := []byte(`<div id="app"></div>`)
		replacement := append([]byte(`<div id="app">`), body...)
		replacement = append(replacement, []byte(`</div>`)...)
		result = bytes.Replace(result, appDiv, replacement, 1)
	} else {
		result = injectSiteTitle(result, settingsJSON)
		result = injectIntoNoscript(result, RenderGuideLinks(s.landingList))
	}
	// Apply custom branding favicon before the browser paints the static default.
	result = injectSiteFavicon(result, settingsJSON)

	return result
}

// removeStaticHomeFAQ strips the homepage FAQPage JSON-LD block baked into
// index.html. Applied only to landing pages: each injects its own page-specific
// FAQPage via BuildLandingHead, and keeping the homepage block too would place two
// FAQPage entities — one not matching the page's visible content — on the URL.
// It removes the first <script type="application/ld+json"> block containing
// "FAQPage", so unrelated JSON-LD (Organization/WebSite/…) is left untouched.
func removeStaticHomeFAQ(htmlBytes []byte) []byte {
	open := []byte(`<script type="application/ld+json">`)
	closeTag := []byte(`</script>`)
	search := 0
	for {
		rel := bytes.Index(htmlBytes[search:], open)
		if rel == -1 {
			return htmlBytes
		}
		start := search + rel
		relClose := bytes.Index(htmlBytes[start:], closeTag)
		if relClose == -1 {
			return htmlBytes
		}
		end := start + relClose + len(closeTag)
		if bytes.Contains(htmlBytes[start:end], []byte(`"FAQPage"`)) {
			// Swallow trailing whitespace left by the removed block.
			for end < len(htmlBytes) {
				switch htmlBytes[end] {
				case '\n', '\r', ' ', '\t':
					end++
					continue
				}
				break
			}
			var buf bytes.Buffer
			buf.Write(htmlBytes[:start])
			buf.Write(htmlBytes[end:])
			return buf.Bytes()
		}
		search = end
	}
}

// externalizeSiteLogo rewrites a data: URI site_logo in the injected settings
// JSON to its SiteLogoHref URL, so the page references the image instead of
// embedding it (see SiteLogoHref). Other settings pass through untouched.
func externalizeSiteLogo(settingsJSON []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(settingsJSON, &m); err != nil {
		return settingsJSON
	}
	raw, ok := m["site_logo"]
	if !ok {
		return settingsJSON
	}
	var logo string
	if err := json.Unmarshal(raw, &logo); err != nil || !isDataImageURI(logo) {
		return settingsJSON
	}
	href, err := json.Marshal(SiteLogoHref(logo))
	if err != nil {
		return settingsJSON
	}
	m["site_logo"] = href
	out, err := json.Marshal(m)
	if err != nil {
		return settingsJSON
	}
	return out
}

// metaDescription returns the unescaped content of the first
// <meta name="description" content="…"> tag, or "" when absent.
func metaDescription(htmlBytes []byte) string {
	marker := []byte(`<meta name="description" content="`)
	start := bytes.Index(htmlBytes, marker)
	if start == -1 {
		return ""
	}
	valStart := start + len(marker)
	rel := bytes.IndexByte(htmlBytes[valStart:], '"')
	if rel == -1 {
		return ""
	}
	return htmlpkg.UnescapeString(string(htmlBytes[valStart : valStart+rel]))
}

// removeNoscript drops the first <noscript>…</noscript> block (and the
// whitespace after it).
func removeNoscript(htmlBytes []byte) []byte {
	start := bytes.Index(htmlBytes, []byte("<noscript>"))
	if start == -1 {
		return htmlBytes
	}
	rel := bytes.Index(htmlBytes[start:], []byte("</noscript>"))
	if rel == -1 {
		return htmlBytes
	}
	end := start + rel + len("</noscript>")
	for end < len(htmlBytes) && (htmlBytes[end] == '\n' || htmlBytes[end] == ' ' || htmlBytes[end] == '\t' || htmlBytes[end] == '\r') {
		end++
	}
	var buf bytes.Buffer
	buf.Write(htmlBytes[:start])
	buf.Write(htmlBytes[end:])
	return buf.Bytes()
}

// injectIntoNoscript inserts fragment right before the first </noscript>.
func injectIntoNoscript(htmlBytes, fragment []byte) []byte {
	if len(fragment) == 0 {
		return htmlBytes
	}
	closeTag := []byte("</noscript>")
	idx := bytes.Index(htmlBytes, closeTag)
	if idx == -1 {
		return htmlBytes
	}
	var buf bytes.Buffer
	buf.Grow(len(htmlBytes) + len(fragment))
	buf.Write(htmlBytes[:idx])
	buf.Write(fragment)
	buf.Write(htmlBytes[idx:])
	return buf.Bytes()
}

// setMetaDescription replaces the content value of the static
// <meta name="description" content="…"> tag with desc. No-op when desc is empty
// (keeps the site-wide fallback from index.html) or the tag is absent. Used to give
// each SEO landing page its own meta description instead of the homepage's.
func setMetaDescription(htmlBytes []byte, desc string) []byte {
	if strings.TrimSpace(desc) == "" {
		return htmlBytes
	}
	marker := []byte(`<meta name="description" content="`)
	start := bytes.Index(htmlBytes, marker)
	if start == -1 {
		return htmlBytes
	}
	valStart := start + len(marker)
	rel := bytes.IndexByte(htmlBytes[valStart:], '"')
	if rel == -1 {
		return htmlBytes
	}
	valEnd := valStart + rel
	var buf bytes.Buffer
	buf.Write(htmlBytes[:valStart])
	buf.WriteString(htmlpkg.EscapeString(desc))
	buf.Write(htmlBytes[valEnd:])
	return buf.Bytes()
}

// setHtmlLang sets the lang attribute on the root <html lang="…"> element. The
// base index.html ships lang="zh-CN"; English landing pages need lang="en" so the
// page language matches its content for crawlers and assistive tech.
func setHtmlLang(htmlBytes []byte, lang string) []byte {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return htmlBytes
	}
	marker := []byte(`<html lang="`)
	start := bytes.Index(htmlBytes, marker)
	if start == -1 {
		return htmlBytes
	}
	valStart := start + len(marker)
	rel := bytes.IndexByte(htmlBytes[valStart:], '"')
	if rel == -1 {
		return htmlBytes
	}
	valEnd := valStart + rel
	var buf bytes.Buffer
	buf.Write(htmlBytes[:valStart])
	buf.WriteString(htmlpkg.EscapeString(lang))
	buf.Write(htmlBytes[valEnd:])
	return buf.Bytes()
}

// setTitle replaces the <title>…</title> contents with title.
func setTitle(html []byte, title string) []byte {
	titleStart := bytes.Index(html, []byte("<title>"))
	titleEnd := bytes.Index(html, []byte("</title>"))
	if titleStart == -1 || titleEnd == -1 || titleEnd <= titleStart {
		return html
	}
	var buf bytes.Buffer
	buf.Write(html[:titleStart])
	buf.WriteString("<title>" + title + "</title>")
	buf.Write(html[titleEnd+len("</title>"):])
	return buf.Bytes()
}

// injectSiteFavicon replaces the static favicon with a configured, browser-safe image URL.
func injectSiteFavicon(html, settingsJSON []byte) []byte {
	var cfg struct {
		SiteLogo string `json:"site_logo"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil {
		return html
	}

	logoURL := safeImageURL(cfg.SiteLogo)
	if logoURL == "" {
		return html
	}

	linkStart := bytes.Index(html, []byte(`<link rel="icon"`))
	if linkStart == -1 {
		return html
	}
	linkEndOffset := bytes.IndexByte(html[linkStart:], '>')
	if linkEndOffset == -1 {
		return html
	}
	linkEnd := linkStart + linkEndOffset + 1
	replacement := []byte(`<link rel="icon" href="` + htmlpkg.EscapeString(logoURL) + `" />`)

	var buf bytes.Buffer
	buf.Write(html[:linkStart])
	buf.Write(replacement)
	buf.Write(html[linkEnd:])
	return buf.Bytes()
}

func safeImageURL(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		return trimmed
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:image/") {
		return trimmed
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return trimmed
}

// injectSiteTitle replaces the static <title> in HTML with the configured site name.
// This ensures the browser tab shows the correct title before JS executes.
// A static title that already names the site is a deliberate, keyword-rich
// homepage title in index.html and is kept as-is.
func injectSiteTitle(html, settingsJSON []byte) []byte {
	var cfg struct {
		SiteName string `json:"site_name"`
	}
	if err := json.Unmarshal(settingsJSON, &cfg); err != nil || cfg.SiteName == "" {
		return html
	}
	if current := currentTitle(html); current != "" && strings.Contains(htmlpkg.UnescapeString(current), cfg.SiteName) {
		return html
	}
	return setTitle(html, htmlpkg.EscapeString(cfg.SiteName)+" - AI API Gateway")
}

// currentTitle returns the raw contents of the first <title>…</title>.
func currentTitle(html []byte) string {
	start := bytes.Index(html, []byte("<title>"))
	end := bytes.Index(html, []byte("</title>"))
	if start == -1 || end == -1 || end <= start {
		return ""
	}
	return string(html[start+len("<title>") : end])
}

// replaceNoncePlaceholder replaces the nonce placeholder with actual nonce value
func replaceNoncePlaceholder(html []byte, nonce string) []byte {
	return bytes.ReplaceAll(html, []byte(NonceHTMLPlaceholder), []byte(nonce))
}

// ServeEmbeddedFrontend returns a middleware for serving embedded frontend
// This is the legacy function for backward compatibility when no settings provider is available
func ServeEmbeddedFrontend() gin.HandlerFunc {
	distFS, err := fs.Sub(frontendFS, "dist")
	if err != nil {
		panic("failed to get dist subdirectory: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(distFS))
	overrideDir := filepath.Join("data", "public")

	return func(c *gin.Context) {
		path := c.Request.URL.Path

		if shouldBypassEmbeddedFrontend(path) {
			c.Next()
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		if cleanPath != "index.html" {
			if tryServeOverrideFile(c, overrideDir, cleanPath) {
				return
			}
		}

		if file, err := distFS.Open(cleanPath); err == nil {
			_ = file.Close()
			applyStaticAssetCacheHeaders(c.Writer.Header(), cleanPath)
			fileServer.ServeHTTP(c.Writer, c.Request)
			c.Abort()
			return
		}

		if cleanPath != "index.html" && isEmbeddedAssetPath(cleanPath) {
			serveMissingAsset(c)
			return
		}
		serveIndexHTML(c, distFS)
	}
}

func serveMissingAsset(c *gin.Context) {
	c.Header("Cache-Control", missingAssetCacheControl)
	c.String(http.StatusNotFound, "asset not found")
	c.Abort()
}

// tryServeOverrideFile is a standalone version of tryServeOverride for legacy usage.
func tryServeOverrideFile(c *gin.Context, overrideDir, cleanPath string) bool {
	if overrideDir == "" {
		return false
	}
	filePath := filepath.Join(overrideDir, filepath.Clean("/"+cleanPath))
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return false
	}
	c.File(filePath)
	c.Abort()
	return true
}

func shouldBypassEmbeddedFrontend(path string) bool {
	trimmed := strings.TrimSpace(path)
	return strings.HasPrefix(trimmed, "/api/") ||
		trimmed == "/.well-known/oauth-protected-resource" ||
		trimmed == "/.well-known/oauth-protected-resource/api/v1/mcp" ||
		trimmed == "/.well-known/oauth-authorization-server" ||
		strings.HasPrefix(trimmed, "/v1/") ||
		strings.HasPrefix(trimmed, "/v1beta/") ||
		strings.HasPrefix(trimmed, "/backend-api/") ||
		strings.HasPrefix(trimmed, "/antigravity/") ||
		strings.HasPrefix(trimmed, "/setup/") ||
		trimmed == "/health" ||
		trimmed == "/models" ||
		strings.HasPrefix(trimmed, "/models/") ||
		trimmed == "/responses" ||
		strings.HasPrefix(trimmed, "/responses/") ||
		trimmed == "/chat/completions" ||
		trimmed == "/embeddings" ||
		trimmed == "/messages/count_tokens" ||
		trimmed == "/alpha/search" ||
		trimmed == "/web_search" ||
		trimmed == "/x_search" ||
		trimmed == "/tts" ||
		trimmed == "/stt" ||
		trimmed == "/realtime" ||
		trimmed == "/custom-voices" ||
		strings.HasPrefix(trimmed, "/custom-voices/") ||
		trimmed == "/contents/generations/tasks" ||
		strings.HasPrefix(trimmed, "/contents/generations/tasks/") ||
		trimmed == "/v3/contents/generations/tasks" ||
		strings.HasPrefix(trimmed, "/v3/contents/generations/tasks/") ||
		strings.HasPrefix(trimmed, "/images/") ||
		trimmed == "/videos" ||
		strings.HasPrefix(trimmed, "/videos/") ||
		trimmed == "/robots.txt" ||
		trimmed == "/sitemap.xml" ||
		trimmed == "/llms.txt" ||
		trimmed == "/llms-full.txt" ||
		trimmed == SiteLogoPath
}

func serveIndexHTML(c *gin.Context, fsys fs.FS) {
	file, err := fsys.Open("index.html")
	if err != nil {
		c.String(http.StatusNotFound, "Frontend not found")
		c.Abort()
		return
	}
	defer func() { _ = file.Close() }()

	content, err := io.ReadAll(file)
	if err != nil {
		c.String(http.StatusInternalServerError, "Failed to read index.html")
		c.Abort()
		return
	}

	c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	c.Abort()
}

func HasEmbeddedFrontend() bool {
	_, err := frontendFS.ReadFile("dist/index.html")
	return err == nil
}
