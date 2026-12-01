// Label Press: a small local app that prints product labels from Shopify orders.
// It runs in a Docker container, serves one page to the browser on this
// computer, and stores everything in its data folder.
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var indexHTML []byte

//go:embed icon.png
var iconPNG []byte

const defaultAPIVersion = "2026-07"

var (
	port     = "8737"
	dataDir  string
	safeRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
	sizeRe   = regexp.MustCompile(`^(\d+(?:\.\d+)?)x(\d+(?:\.\d+)?)$`)
	nameRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,120}\.pdf$`)
	shopRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.myshopify\.com$`)
	artTypes = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/svg+xml": "svg"}
	artMime  = map[string]string{"png": "image/png", "jpg": "image/jpeg", "webp": "image/webp", "svg": "image/svg+xml"}
	client   = &http.Client{Timeout: 30 * time.Second}
)

const maxBody = 80 << 20

type problem struct {
	status int
	msg    string
	code   string
}

func (p *problem) Error() string { return p.msg }
func fail(status int, format string, a ...any) *problem {
	return &problem{status: status, msg: fmt.Sprintf(format, a...)}
}

// ---------- config and Shopify ----------

type config struct {
	Shop         string `json:"shop"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Token        string `json:"token,omitempty"`
	APIVersion   string `json:"api_version,omitempty"`
	// Set when the store owner approved the app in the browser (authorization code grant).
	RefreshToken  string `json:"refresh_token,omitempty"`
	AccessToken   string `json:"access_token,omitempty"`
	AccessExpires int64  `json:"access_expires,omitempty"`
}

func (c config) ready() bool {
	return c.Shop != "" && (c.Token != "" || c.RefreshToken != "" || (c.ClientID != "" && c.ClientSecret != ""))
}
func (c config) version() string {
	if c.APIVersion != "" {
		return c.APIVersion
	}
	return defaultAPIVersion
}

func configPath() string { return filepath.Join(dataDir, "config.json") }

func loadConfig() (config, error) {
	var c config
	b, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fail(500, "Could not read the saved Shopify connection.")
	}
	if json.Unmarshal(b, &c) != nil {
		return config{}, fail(500, "The saved Shopify connection is damaged. Connect your store again in Setup.")
	}
	return c, nil
}

func saveConfig(c config) error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return writeAtomic(configPath(), b, 0o600)
}

// Accepts "my-store", "my-store.myshopify.com" or a pasted admin URL.
func normalizeShop(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	if strings.HasPrefix(s, "admin.shopify.com/store/") {
		s = strings.TrimPrefix(s, "admin.shopify.com/store/")
	}
	s = strings.SplitN(s, "/", 2)[0]
	if s != "" && !strings.Contains(s, ".") {
		s += ".myshopify.com"
	}
	if !shopRe.MatchString(s) {
		return "", fail(400, "That store address does not look right. Use the one that ends in .myshopify.com, for example your-store.myshopify.com. Your own web address (like yourroastery.com) will not work here.")
	}
	return s, nil
}

// shopBase is the store's address. The override exists only so the app can be tested without a real store.
func shopBase(c config) string {
	if v := os.Getenv("LABEL_PRESS_TEST_SHOPIFY"); v != "" {
		return v
	}
	return "https://" + c.Shop
}

var tok struct {
	sync.Mutex
	key     string
	value   string
	expires time.Time
}

// The write permission is only for marking pickup orders ready and picked up. Everything else reads.
const scopes = "read_orders,read_products,read_customers,read_merchant_managed_fulfillment_orders,write_merchant_managed_fulfillment_orders"

func redirectURI() string { return "http://127.0.0.1:" + port + "/auth/callback" }

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

func postToken(c config, form url.Values) (tokenReply, int, string, error) {
	var out tokenReply
	req, _ := http.NewRequest("POST", shopBase(c)+"/admin/oauth/access_token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return out, 0, "", netProblem(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	json.Unmarshal(body, &out)
	return out, resp.StatusCode, string(body), nil
}

// A store approved in the browser gets a short-lived access token plus a
// refresh token. Each refresh returns a new pair, which must be saved.
func approvedToken(fresh bool) (string, error) {
	tok.Lock()
	defer tok.Unlock()
	c, err := loadConfig()
	if err != nil {
		return "", err
	}
	if c.RefreshToken == "" {
		return "", fail(400, "Your Shopify store is not connected yet. Open Setup and connect it.")
	}
	if !fresh && c.AccessToken != "" && time.Now().Unix() < c.AccessExpires-120 {
		return c.AccessToken, nil
	}
	out, status, _, err := postToken(c, url.Values{"client_id": {c.ClientID}, "client_secret": {c.ClientSecret}, "grant_type": {"refresh_token"}, "refresh_token": {c.RefreshToken}})
	if err != nil {
		return "", err
	}
	if status == 400 || status == 401 {
		return "", fail(502, "Your Shopify approval has expired, which happens after about three months without use. Open Setup, disconnect, and connect again.")
	}
	if status != 200 || out.AccessToken == "" {
		return "", fail(502, "Shopify could not renew the connection (%d). Try again in a moment.", status)
	}
	c.AccessToken = out.AccessToken
	if out.RefreshToken != "" {
		c.RefreshToken = out.RefreshToken
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	c.AccessExpires = time.Now().Unix() + out.ExpiresIn
	if err := saveConfig(c); err != nil {
		return "", fail(500, "Could not save the renewed Shopify connection on this computer.")
	}
	return c.AccessToken, nil
}

func accessToken(c config, fresh bool) (string, error) {
	if c.RefreshToken != "" {
		return approvedToken(fresh)
	}
	if c.Token != "" {
		return c.Token, nil
	}
	tok.Lock()
	defer tok.Unlock()
	key := c.Shop + "|" + c.ClientID + "|" + c.ClientSecret
	if !fresh && tok.key == key && time.Now().Before(tok.expires) {
		return tok.value, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.ClientID}, "client_secret": {c.ClientSecret}}
	resp, err := client.PostForm(shopBase(c)+"/admin/oauth/access_token", form)
	if err != nil {
		return "", netProblem(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	text := string(body)
	if strings.Contains(text, "shop_not_permitted") {
		return "", &problem{status: 502, code: "shop_not_permitted", msg: "Shopify will not hand out access for this store from the Client ID and secret alone. It needs you to approve the app in your browser."}
	}
	if resp.StatusCode == 404 {
		return "", fail(502, "Shopify could not find the store %s. Check the store address.", c.Shop)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(body, &out) != nil || out.AccessToken == "" {
		return "", fail(502, "Shopify did not accept the Client ID and Client secret. Copy both again from the app's Settings page in the Dev Dashboard, and make sure the app is installed on this store.")
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	tok.key, tok.value = key, out.AccessToken
	tok.expires = time.Now().Add(time.Duration(out.ExpiresIn)*time.Second - 5*time.Minute)
	return tok.value, nil
}

func netProblem(err error) *problem {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fail(502, "Could not reach Shopify. Check the internet connection and the store address.")
	}
	return fail(502, "Could not reach Shopify. Check the internet connection.")
}

func shopifyCall(c config, payload []byte) ([]byte, error) {
	if !c.ready() {
		return nil, fail(400, "Your Shopify store is not connected yet. Open Setup and connect it.")
	}
	for attempt := 0; ; attempt++ {
		token, err := accessToken(c, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, _ := http.NewRequest("POST", shopBase(c)+"/admin/api/"+c.version()+"/graphql.json", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Shopify-Access-Token", token)
		req.Header.Set("User-Agent", "LabelPress/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return nil, netProblem(err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == 200 && json.Valid(body):
			return body, nil
		case resp.StatusCode == 401 && c.Token == "" && attempt == 0:
			continue // the 24-hour token expired early; fetch a new one and retry once
		case resp.StatusCode == 401 || resp.StatusCode == 403:
			return nil, fail(502, "Shopify refused the connection (%d). Open Setup and connect your store again.", resp.StatusCode)
		case resp.StatusCode == 404:
			return nil, fail(502, "Shopify could not find the store %s. Open Setup and check the store address.", c.Shop)
		case resp.StatusCode == 429:
			return nil, fail(502, "Shopify is busy. Wait a few seconds and try again.")
		default:
			return nil, fail(502, "Shopify answered with an error (%d). Try again in a moment.", resp.StatusCode)
		}
	}
}

// Checks credentials against the store and reports which permissions are missing.
func testConnection(c config) (map[string]any, error) {
	q, _ := json.Marshal(map[string]any{"query": "{ shop { name } currentAppInstallation { accessScopes { handle } } }"})
	body, err := shopifyCall(c, q)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data struct {
			Shop                   struct{ Name string }
			CurrentAppInstallation struct {
				AccessScopes []struct{ Handle string }
			}
		}
		Errors []struct{ Message string }
	}
	json.Unmarshal(body, &out)
	if out.Data.Shop.Name == "" {
		msg := "Shopify connected but would not share the store's details."
		if len(out.Errors) > 0 {
			msg += " (" + out.Errors[0].Message + ")"
		}
		return nil, fail(502, "%s", msg)
	}
	have := map[string]bool{}
	for _, s := range out.Data.CurrentAppInstallation.AccessScopes {
		have[s.Handle] = true
		if strings.HasPrefix(s.Handle, "write_") {
			have["read_"+strings.TrimPrefix(s.Handle, "write_")] = true
		}
	}
	missing := func(list ...string) []string {
		m := []string{}
		for _, s := range list {
			if !have[s] {
				m = append(m, s)
			}
		}
		return m
	}
	return map[string]any{"ok": true, "shopName": out.Data.Shop.Name, "shop": c.Shop,
		"missingRequired": missing("read_orders", "read_products"),
		"missingOptional": missing("read_customers", "read_merchant_managed_fulfillment_orders", "write_merchant_managed_fulfillment_orders")}, nil
}

// ---------- approval in the browser ----------

var pending struct {
	sync.Mutex
	cfg   config
	state string
	at    time.Time
}

func startApproval(c config) string {
	b := make([]byte, 16)
	rand.Read(b)
	pending.Lock()
	pending.cfg, pending.state, pending.at = c, hex.EncodeToString(b), time.Now()
	state := pending.state
	pending.Unlock()
	q := url.Values{"client_id": {c.ClientID}, "scope": {scopes}, "redirect_uri": {redirectURI()}, "state": {state}}
	return shopBase(c) + "/admin/oauth/authorize?" + q.Encode()
}

// Shopify signs the values it sends back; check them before trusting the code.
func validCallback(q url.Values, secret string) bool {
	keys := []string{}
	for k := range q {
		if k != "hmac" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := []string{}
	for _, k := range keys {
		parts = append(parts, k+"="+q.Get(k))
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.Join(parts, "&")))
	want := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(want), []byte(q.Get("hmac"))) == 1
}

func finishApproval(q url.Values) error {
	pending.Lock()
	c, state, at := pending.cfg, pending.state, pending.at
	pending.Unlock()
	if state == "" || time.Since(at) > 15*time.Minute {
		return fail(400, "This approval link is too old. Go back to Label Press, open Setup, and press Connect again.")
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 || q.Get("shop") != c.Shop || !shopRe.MatchString(q.Get("shop")) || !validCallback(q, c.ClientSecret) {
		return fail(400, "Shopify's reply did not check out, so nothing was connected. Go back to Label Press, open Setup, and press Connect again.")
	}
	if q.Get("code") == "" {
		return fail(400, "Shopify did not approve the connection. Go back to Label Press, open Setup, and press Connect again.")
	}
	out, status, body, err := postToken(c, url.Values{"client_id": {c.ClientID}, "client_secret": {c.ClientSecret}, "code": {q.Get("code")}, "expiring": {"1"}})
	if err != nil {
		return err
	}
	if status != 200 || out.AccessToken == "" {
		if len(body) > 200 {
			body = body[:200]
		}
		return fail(502, "Shopify approved the app but would not issue access (%d). Check that the Client secret is the current one, then press Connect again. Shopify said: %s", status, body)
	}
	if out.RefreshToken == "" {
		// Shopify issued a token that does not expire: keep it as a plain token.
		c = config{Shop: c.Shop, Token: out.AccessToken, APIVersion: c.APIVersion}
	} else {
		if out.ExpiresIn <= 0 {
			out.ExpiresIn = 3600
		}
		c.AccessToken, c.RefreshToken, c.AccessExpires = out.AccessToken, out.RefreshToken, time.Now().Unix()+out.ExpiresIn
	}
	if err := saveConfig(c); err != nil {
		return fail(500, "Shopify approved the connection, but it could not be saved on this computer.")
	}
	pending.Lock()
	pending.state = ""
	pending.Unlock()
	return nil
}

func messagePage(w http.ResponseWriter, status int, title, text string) {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!DOCTYPE html><meta charset="utf-8"><title>Label Press</title><body style="font:17px/1.5 -apple-system,Helvetica,Arial,sans-serif;max-width:560px;margin:80px auto;padding:0 20px"><h1 style="font-size:24px">%s</h1><p>%s</p><p><a href="/#setup">Back to Label Press</a></p></body>`, esc.Replace(title), esc.Replace(text))
}

// ---------- files ----------

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func docPath(col, id string) (string, error) {
	if !safeRe.MatchString(col) || !safeRe.MatchString(id) {
		return "", fail(400, "Bad document name.")
	}
	return filepath.Join(dataDir, "data", col, id+".json"), nil
}

func findArt(id string) (string, string, error) {
	if !safeRe.MatchString(id) {
		return "", "", fail(400, "Bad artwork name.")
	}
	for ext, mime := range artMime {
		p := filepath.Join(dataDir, "data", "art", id+"."+ext)
		if _, err := os.Stat(p); err == nil {
			return p, mime, nil
		}
	}
	return "", "", nil
}

// ---------- HTTP ----------

func sendJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(b)
}

func readBody(r *http.Request) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, fail(400, "The upload was interrupted.")
	}
	if len(b) > maxBody {
		return nil, fail(413, "That file is too large.")
	}
	return b, nil
}

// Names besides 127.0.0.1 and localhost the app may be opened under, from
// LABEL_PRESS_HOSTS (comma separated). Empty unless it runs on a home server
// that other computers on the network open by name.
var extraHosts []string

// Only this computer's own browser page may talk to the app, or a page opened
// under one of the names in LABEL_PRESS_HOSTS.
func guard(r *http.Request) error {
	allowed := map[string]bool{}
	for _, h := range append([]string{"127.0.0.1", "localhost"}, extraHosts...) {
		allowed[h+":"+port] = true
		// A browser leaves the port off the address when it is the web's own.
		if port == "80" {
			allowed[h] = true
		}
	}
	if !allowed[r.Host] {
		return fail(403, "Open the app at http://127.0.0.1:%s", port)
	}
	if r.Method != "GET" {
		if o := r.Header.Get("Origin"); o != "" && !allowed[strings.TrimPrefix(o, "http://")] {
			return fail(403, "Request refused.")
		}
		if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" {
			return fail(403, "Request refused.")
		}
	}
	return nil
}

func handle(w http.ResponseWriter, r *http.Request) {
	err := route(w, r)
	if err == nil {
		return
	}
	var p *problem
	if errors.As(err, &p) {
		sendJSON(w, p.status, map[string]string{"error": p.msg})
		return
	}
	sendJSON(w, 500, map[string]string{"error": "Something went wrong inside Label Press: " + err.Error()})
}

func route(w http.ResponseWriter, r *http.Request) error {
	if err := guard(r); err != nil {
		return err
	}
	parts := []string{}
	for _, s := range strings.Split(r.URL.Path, "/") {
		if s != "" {
			parts = append(parts, s)
		}
	}
	q := r.URL.Query()
	m := r.Method

	if m == "GET" && len(parts) == 0 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(indexHTML)
		return nil
	}
	if m == "GET" && len(parts) == 1 && parts[0] == "icon.png" {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(iconPNG)
		return nil
	}
	if len(parts) == 2 && (parts[0] == "_blob" || parts[0] == "auth") && !signedIn(r) {
		return needSignIn()
	}
	if m == "GET" && len(parts) == 2 && parts[0] == "_blob" {
		path, mime, err := findArt(parts[1])
		if err != nil {
			return err
		}
		if path == "" {
			return fail(404, "Artwork not found.")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b)
		return nil
	}
	if m == "GET" && len(parts) == 2 && parts[0] == "auth" && parts[1] == "callback" {
		if err := finishApproval(q); err != nil {
			var p *problem
			msg := "Something went wrong."
			if errors.As(err, &p) {
				msg = p.msg
			}
			messagePage(w, 400, "Shopify was not connected", msg)
			return nil
		}
		http.Redirect(w, r, "/#setup", http.StatusFound)
		return nil
	}
	if len(parts) < 2 || parts[0] != "api" {
		return fail(404, "Not found.")
	}
	p := parts[1:]
	if done, err := routeAuth(w, r, p); done {
		return err
	}
	if !signedIn(r) {
		// Enough for the page to show its password screen and for the health check, and no more.
		if m == "GET" && len(p) == 1 && p[0] == "status" {
			sendJSON(w, 200, map[string]any{"app": "label-press", "locked": true})
			return nil
		}
		return needSignIn()
	}

	switch {
	case m == "GET" && len(p) == 1 && p[0] == "status":
		c, err := loadConfig()
		if err != nil {
			return err
		}
		_, hasPassword := savedPassword()
		mode := ""
		if c.RefreshToken != "" {
			mode = "approved"
		} else if c.Token != "" {
			mode = "token"
		} else if c.ready() {
			mode = "app"
		}
		sendJSON(w, 200, map[string]any{"app": "label-press", "configured": c.ready(), "shop": c.Shop, "mode": mode, "redirectUri": redirectURI(), "appUrl": "http://127.0.0.1:" + port + "/", "password": hasPassword})

	case m == "POST" && len(p) == 1 && p[0] == "connect":
		body, err := readBody(r)
		if err != nil {
			return err
		}
		var in config
		if json.Unmarshal(body, &in) != nil {
			return fail(400, "Bad request.")
		}
		shop, err := normalizeShop(in.Shop)
		if err != nil {
			return err
		}
		c := config{Shop: shop, ClientID: strings.TrimSpace(in.ClientID), ClientSecret: strings.TrimSpace(in.ClientSecret), Token: strings.TrimSpace(in.Token)}
		if c.Token != "" {
			c.ClientID, c.ClientSecret = "", ""
		} else if c.ClientID == "" || c.ClientSecret == "" {
			return fail(400, "Paste both the Client ID and the Client secret.")
		}
		res, err := testConnection(c)
		if err != nil {
			var pr *problem
			if errors.As(err, &pr) && pr.code == "shop_not_permitted" {
				// The shortcut is closed for this store: ask the owner to approve in the browser.
				sendJSON(w, 200, map[string]any{"needsApproval": true, "authorizeUrl": startApproval(c), "redirectUri": redirectURI()})
				return nil
			}
			return err
		}
		if err := saveConfig(c); err != nil {
			return fail(500, "Connected, but the connection could not be saved on this computer.")
		}
		sendJSON(w, 200, res)

	case m == "GET" && len(p) == 1 && p[0] == "check":
		c, err := loadConfig()
		if err != nil {
			return err
		}
		res, err := testConnection(c)
		if err != nil {
			return err
		}
		sendJSON(w, 200, res)

	case m == "POST" && len(p) == 1 && p[0] == "disconnect":
		if err := os.Remove(configPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		sendJSON(w, 200, map[string]bool{"ok": true})

	case m == "POST" && len(p) == 1 && p[0] == "shopify":
		body, err := readBody(r)
		if err != nil {
			return err
		}
		var in struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if json.Unmarshal(body, &in) != nil || in.Query == "" {
			return fail(400, "Bad request.")
		}
		c, err := loadConfig()
		if err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"query": in.Query, "variables": in.Variables})
		out, err := shopifyCall(c, payload)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(out)

	case m == "GET" && len(p) == 1 && p[0] == "backup":
		b, err := backupBytes()
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/zip")
		// No file name here: the page's link names the file with the date on the person's own computer.
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)

	case m == "POST" && len(p) == 1 && p[0] == "restore":
		counts, err := restoreUpload(r.Body)
		if err != nil {
			return err
		}
		sendJSON(w, 200, map[string]any{"ok": true, "restored": counts})

	case m == "GET" && len(p) == 2 && p[0] == "col":
		if !safeRe.MatchString(p[1]) {
			return fail(400, "Bad collection name.")
		}
		type doc struct {
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		}
		docs := []doc{}
		entries, _ := os.ReadDir(filepath.Join(dataDir, "data", p[1]))
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dataDir, "data", p[1], e.Name()))
			if err == nil && json.Valid(b) {
				docs = append(docs, doc{strings.TrimSuffix(e.Name(), ".json"), b})
			}
		}
		sendJSON(w, 200, map[string]any{"docs": docs})

	case len(p) == 3 && p[0] == "doc":
		path, err := docPath(p[1], p[2])
		if err != nil {
			return err
		}
		switch m {
		case "GET":
			b, err := os.ReadFile(path)
			if err != nil || !json.Valid(b) {
				sendJSON(w, 200, map[string]bool{"exists": false})
				return nil
			}
			sendJSON(w, 200, map[string]any{"exists": true, "data": json.RawMessage(b)})
		case "PUT":
			body, err := readBody(r)
			if err != nil {
				return err
			}
			if !json.Valid(body) {
				return fail(400, "Bad JSON.")
			}
			if err := writeAtomic(path, body, 0o644); err != nil {
				return fail(500, "Could not save to the data folder.")
			}
			sendJSON(w, 200, map[string]bool{"ok": true})
		case "DELETE":
			os.Remove(path)
			sendJSON(w, 200, map[string]bool{"ok": true})
		default:
			return fail(404, "Not found.")
		}

	case m == "POST" && len(p) == 1 && p[0] == "art":
		ext := artTypes[strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])]
		if ext == "" {
			return fail(400, "Use a PNG, JPEG, WebP or SVG file.")
		}
		body, err := readBody(r)
		if err != nil {
			return err
		}
		if len(body) == 0 {
			return fail(400, "That file is empty.")
		}
		id := fmt.Sprintf("%x", time.Now().UnixNano())
		if err := writeAtomic(filepath.Join(dataDir, "data", "art", id+"."+ext), body, 0o644); err != nil {
			return fail(500, "Could not save the artwork.")
		}
		sendJSON(w, 200, map[string]string{"id": id})

	case m == "DELETE" && len(p) == 2 && p[0] == "art":
		path, _, err := findArt(p[1])
		if err != nil {
			return err
		}
		if path != "" {
			os.Remove(path)
		}
		sendJSON(w, 200, map[string]bool{"ok": true})

	case m == "GET" && len(p) == 1 && p[0] == "printers":
		// The printers that announce themselves on the network, for Find printers in Setup.
		found, err := findPrinters(findTime)
		if err != nil {
			return err
		}
		sendJSON(w, 200, map[string]any{"printers": found})

	case m == "GET" && len(p) == 1 && p[0] == "printer":
		// Finds out what kind of printer is at an address: one that takes PDFs, or a receipt printer.
		typed := strings.TrimSpace(q.Get("address"))
		addr, err := parsePrinter(typed)
		if err != nil {
			return err
		}
		rep, ippErr := describePrinter(addr)
		if ippErr == nil {
			sendJSON(w, 200, map[string]any{"kind": "ipp", "name": rep.Name, "dpi": rep.DPI})
			return nil
		}
		// Nothing spoke IPP there. A receipt printer listens on its own port instead. This is only
		// tried when IPP got no answer at all: an office printer that answered must never be sent receipt data.
		var pr *problem
		if errors.As(ippErr, &pr) && pr.code == "unreachable" && !strings.Contains(typed, "/") {
			if hostport, err := parseReceiptPrinter(receiptAddress(typed)); err == nil {
				if sure, err := checkReceipt(hostport, typed); err == nil {
					sendJSON(w, 200, map[string]any{"kind": "receipt", "name": "Receipt printer", "sure": sure})
					return nil
				}
			}
		}
		return ippErr

	case m == "POST" && len(p) == 1 && p[0] == "print":
		body, err := readBody(r)
		if err != nil {
			return err
		}
		if !nameRe.MatchString(q.Get("name")) {
			return fail(400, "Bad file name.")
		}
		if !strings.HasPrefix(string(body[:min(len(body), 4)]), "%PDF") {
			return fail(400, "That is not a PDF.")
		}
		size := sizeRe.FindStringSubmatch(q.Get("size"))
		if size == nil {
			return fail(400, "Bad label size.")
		}
		wIn, _ := strconv.ParseFloat(size[1], 64)
		hIn, _ := strconv.ParseFloat(size[2], 64)
		if wIn <= 0 || hIn <= 0 || wIn > 100 || hIn > 100 {
			return fail(400, "Bad label size.")
		}
		addr, err := parsePrinter(q.Get("address"))
		if err != nil {
			return err
		}
		job, err := printPDF(addr, strings.TrimSuffix(q.Get("name"), ".pdf"), wIn, hIn, body)
		if err != nil {
			return err
		}
		sendJSON(w, 200, map[string]any{"ok": true, "job": job})

	case m == "POST" && len(p) == 1 && p[0] == "receipt":
		hostport, err := parseReceiptPrinter(q.Get("address"))
		if err != nil {
			return err
		}
		width, _ := strconv.Atoi(q.Get("width"))
		rows, _ := strconv.Atoi(q.Get("height"))
		if width < 8 || width > receiptMaxDots || width%8 != 0 || rows < 1 || rows > receiptMaxRows {
			return fail(400, "That is too long to print on a receipt printer.")
		}
		body, err := readBody(r)
		if err != nil {
			return err
		}
		if len(body) != width/8*rows {
			return fail(400, "The print did not arrive whole. Try again.")
		}
		if err := sendReceipt(hostport, strings.TrimSpace(q.Get("address")), receiptJob(width, rows, body)); err != nil {
			return err
		}
		sendJSON(w, 200, map[string]bool{"ok": true})

	default:
		return fail(404, "Not found.")
	}
	return nil
}

func statusURL() string { return "http://127.0.0.1:" + port + "/api/status" }

// Used by the container's health check: exits 0 when the app answers.
func healthy() bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(statusURL())
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var st struct{ App string }
	json.NewDecoder(resp.Body).Decode(&st)
	return st.App == "label-press"
}

func main() {
	if v := os.Getenv("LABEL_PRESS_PORT"); v != "" {
		port = v
	}
	if len(os.Args) > 1 && os.Args[1] == "--health" {
		if !healthy() {
			os.Exit(1)
		}
		return
	}
	dataDir = os.Getenv("LABEL_PRESS_DATA")
	if dataDir == "" {
		dataDir = "data"
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "data"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "Label Press could not use its data folder:", err)
		os.Exit(1)
	}
	// Inside the container the app must listen on every interface so Docker can
	// reach it; docker-compose.yml publishes the port to this computer only.
	bind := os.Getenv("LABEL_PRESS_BIND")
	if bind == "" {
		bind = "127.0.0.1"
	}
	for _, h := range strings.Split(os.Getenv("LABEL_PRESS_HOSTS"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			extraHosts = append(extraHosts, h)
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(bind, port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Label Press could not start:", err)
		os.Exit(1)
	}
	fmt.Println("Label Press is running. Open http://127.0.0.1:" + port + "/")
	srv := &http.Server{Handler: http.HandlerFunc(handle), ReadHeaderTimeout: 10 * time.Second}
	srv.Serve(ln)
}
