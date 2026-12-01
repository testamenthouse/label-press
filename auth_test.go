package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// A fresh, empty data folder and no remembered password, for one test.
func freshApp(t *testing.T) {
	t.Helper()
	old := dataDir
	dataDir = t.TempDir()
	os.MkdirAll(dataDir+"/data", 0o755)
	reset := func() {
		auth.Lock()
		auth.loaded, auth.p, auth.fails, auth.until = false, passwordFile{}, 0, time.Time{}
		auth.Unlock()
	}
	reset()
	t.Cleanup(func() { dataDir = old; reset() })
}

// One request to the app as a browser on this computer would send it.
func call(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:"+port+path, strings.NewReader(body))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handle(w, r)
	return w
}

func sessionOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	return nil
}

func TestNoPasswordMeansOpen(t *testing.T) {
	freshApp(t)
	if w := call("GET", "/api/col/designs", "", nil); w.Code != 200 {
		t.Fatalf("with no password the app answered %d", w.Code)
	}
	var st map[string]any
	json.Unmarshal(call("GET", "/api/status", "", nil).Body.Bytes(), &st)
	if st["locked"] != nil || st["password"] != false {
		t.Errorf("status with no password: %v", st)
	}
	if w := call("POST", "/api/session", `{"password":"anything at all"}`, nil); w.Code != 400 {
		t.Errorf("signing in with no password set answered %d", w.Code)
	}
}

func TestPasswordLocksEverything(t *testing.T) {
	freshApp(t)
	if w := call("PUT", "/api/password", `{"password":"short"}`, nil); w.Code != 400 {
		t.Fatalf("a short password answered %d", w.Code)
	}
	set := call("PUT", "/api/password", `{"password":"roast-day-9"}`, nil)
	mine := sessionOf(set)
	if set.Code != 200 || mine == nil {
		t.Fatalf("setting the password answered %d, cookie %v", set.Code, mine)
	}
	if b, _ := os.ReadFile(passwordPath()); strings.Contains(string(b), "roast-day-9") || len(b) == 0 {
		t.Fatal("the password file is missing or holds the password itself")
	}
	if fi, _ := os.Stat(passwordPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("the password file is readable by others: %v", fi.Mode().Perm())
	}

	// Without the cookie: only the page, the icon and a bare status answer.
	for _, path := range []string{"/api/col/designs", "/api/doc/config/main", "/api/backup", "/api/check", "/_blob/abc", "/auth/callback"} {
		if w := call("GET", path, "", nil); w.Code != 401 {
			t.Errorf("GET %s without signing in answered %d", path, w.Code)
		}
	}
	for _, c := range [][2]string{{"PUT", "/api/doc/config/main"}, {"POST", "/api/shopify"}, {"POST", "/api/print"}, {"POST", "/api/restore"}, {"POST", "/api/disconnect"}, {"DELETE", "/api/art/abc"}} {
		if w := call(c[0], c[1], `{}`, nil); w.Code != 401 {
			t.Errorf("%s %s without signing in answered %d", c[0], c[1], w.Code)
		}
	}
	if w := call("GET", "/", "", nil); w.Code != 200 {
		t.Errorf("the page itself answered %d", w.Code)
	}
	var st map[string]any
	json.Unmarshal(call("GET", "/api/status", "", nil).Body.Bytes(), &st)
	if st["locked"] != true || st["app"] != "label-press" || st["shop"] != nil {
		t.Errorf("status while locked: %v", st)
	}

	// With it, everything answers again.
	if w := call("GET", "/api/col/designs", "", mine); w.Code != 200 {
		t.Errorf("signed in, the app answered %d", w.Code)
	}
	json.Unmarshal(call("GET", "/api/status", "", mine).Body.Bytes(), &st)
	if st["password"] != true {
		t.Errorf("status when signed in: %v", st)
	}

	// Signing in from another browser.
	if w := call("POST", "/api/session", `{"password":"wrong-one-1"}`, nil); w.Code != 403 || sessionOf(w) != nil {
		t.Errorf("a wrong password answered %d", w.Code)
	}
	in := call("POST", "/api/session", `{"password":"roast-day-9"}`, nil)
	theirs := sessionOf(in)
	if in.Code != 200 || theirs == nil {
		t.Fatalf("the right password answered %d", in.Code)
	}
	if !theirs.HttpOnly || theirs.SameSite != http.SameSiteLaxMode {
		t.Errorf("the sign-in cookie is not HttpOnly and Lax: %+v", theirs)
	}

	// A cookie that was changed, or has run out, is not a sign-in.
	exp, sig, _ := strings.Cut(theirs.Value, ".")
	for _, v := range []string{"9999999999." + sig, exp + ".00" + sig[2:], "1." + sessionSign(auth.p, "1"), "nonsense"} {
		if w := call("GET", "/api/col/designs", "", &http.Cookie{Name: sessionCookie, Value: v}); w.Code != 401 {
			t.Errorf("a made-up cookie %q answered %d", v, w.Code)
		}
	}
}

func TestChangingAndRemovingThePassword(t *testing.T) {
	freshApp(t)
	mine := sessionOf(call("PUT", "/api/password", `{"password":"roast-day-9"}`, nil))

	if w := call("PUT", "/api/password", `{"password":"another-one-2"}`, nil); w.Code != 401 {
		t.Errorf("changing it without signing in answered %d", w.Code)
	}
	if w := call("PUT", "/api/password", `{"password":"another-one-2","current":"wrong-one-1"}`, mine); w.Code != 403 {
		t.Errorf("changing it with the wrong current password answered %d", w.Code)
	}
	if w := call("DELETE", "/api/password", `{}`, mine); w.Code != 403 || !strings.Contains(w.Body.String(), "first") {
		t.Errorf("removing it with no current password answered %d %s", w.Code, w.Body)
	}
	changed := call("PUT", "/api/password", `{"password":"another-one-2","current":"roast-day-9"}`, mine)
	next := sessionOf(changed)
	if changed.Code != 200 || next == nil {
		t.Fatalf("changing it answered %d", changed.Code)
	}
	// Everybody signed in under the old password is signed out.
	if w := call("GET", "/api/col/designs", "", mine); w.Code != 401 {
		t.Errorf("the old sign-in still worked after the change: %d", w.Code)
	}
	if w := call("POST", "/api/session", `{"password":"roast-day-9"}`, nil); w.Code != 403 {
		t.Errorf("the old password still signed in: %d", w.Code)
	}
	if w := call("GET", "/api/col/designs", "", next); w.Code != 200 {
		t.Errorf("the new sign-in answered %d", w.Code)
	}

	// The saved password is read back from the file, as after a restart.
	auth.Lock()
	auth.loaded = false
	auth.Unlock()
	if w := call("GET", "/api/col/designs", "", next); w.Code != 200 {
		t.Errorf("after a restart the sign-in answered %d", w.Code)
	}
	if w := call("GET", "/api/col/designs", "", nil); w.Code != 401 {
		t.Errorf("after a restart the app was open: %d", w.Code)
	}

	if w := call("DELETE", "/api/password", `{"current":"another-one-2"}`, next); w.Code != 200 {
		t.Fatalf("removing it answered %d", w.Code)
	}
	if _, err := os.Stat(passwordPath()); !os.IsNotExist(err) {
		t.Error("the password file is still there")
	}
	if w := call("GET", "/api/col/designs", "", nil); w.Code != 200 {
		t.Errorf("with the password removed the app answered %d", w.Code)
	}
}

func TestTooManyWrongPasswords(t *testing.T) {
	freshApp(t)
	call("PUT", "/api/password", `{"password":"roast-day-9"}`, nil)
	for i := 0; i < triesAllowed; i++ {
		if w := call("POST", "/api/session", `{"password":"wrong-one-1"}`, nil); w.Code != 403 {
			t.Fatalf("wrong try %d answered %d", i+1, w.Code)
		}
	}
	// Now even the right one has to wait.
	if w := call("POST", "/api/session", `{"password":"roast-day-9"}`, nil); w.Code != 429 || sessionOf(w) != nil {
		t.Fatalf("after too many tries the right password answered %d", w.Code)
	}
	auth.Lock()
	auth.until = time.Now().Add(-time.Second)
	auth.Unlock()
	if w := call("POST", "/api/session", `{"password":"roast-day-9"}`, nil); w.Code != 200 {
		t.Errorf("after the wait the right password answered %d", w.Code)
	}
	auth.Lock()
	fails := auth.fails
	auth.Unlock()
	if fails != 0 {
		t.Errorf("a good sign-in left the count at %d", fails)
	}
}

// The container's health check asks for the status with no cookie.
func TestHealthCheckSeesALockedApp(t *testing.T) {
	freshApp(t)
	call("PUT", "/api/password", `{"password":"roast-day-9"}`, nil)
	var st struct{ App string }
	json.Unmarshal(call("GET", "/api/status", "", nil).Body.Bytes(), &st)
	if st.App != "label-press" {
		t.Errorf("a locked app does not say it is Label Press: %+v", st)
	}
}
