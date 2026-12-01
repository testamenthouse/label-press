// The app's one password. There is none until somebody sets one in Setup; once
// there is, nothing but the sign-in page answers without it.
package main

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "lp_session"
	sessionLength = 30 * 24 * time.Hour
	passwordMin   = 8
	passwordIter  = 600000
	// This many wrong passwords in a row and sign-in stops for a while, longer each time.
	triesAllowed = 5
	triesWait    = 30 * time.Second
	triesWaitMax = 15 * time.Minute
)

// What is kept about the password: never the password itself. Key signs the
// sign-in cookies, so a new one signs everybody out.
type passwordFile struct {
	Salt string `json:"salt"`
	Hash string `json:"hash"`
	Iter int    `json:"iter"`
	Key  string `json:"key"`
}

var auth struct {
	sync.Mutex
	loaded bool
	p      passwordFile
	fails  int
	until  time.Time
}

// Beside config.json and outside data/data, so it is in no backup and
// disconnecting the store does not remove it.
func passwordPath() string { return filepath.Join(dataDir, "password.json") }

// The saved password record; ok is false when the app has no password.
func savedPassword() (p passwordFile, ok bool) {
	auth.Lock()
	defer auth.Unlock()
	if !auth.loaded {
		auth.p = passwordFile{}
		if b, err := os.ReadFile(passwordPath()); err == nil {
			json.Unmarshal(b, &auth.p)
		}
		auth.loaded = true
	}
	return auth.p, auth.p.Hash != "" && auth.p.Key != ""
}

func hashPassword(password, saltHex string, iter int) string {
	salt, _ := hex.DecodeString(saltHex)
	k, err := pbkdf2.Key(sha256.New, password, salt, iter, 32)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(k)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func passwordMatches(p passwordFile, password string) bool {
	got := hashPassword(password, p.Salt, p.Iter)
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(p.Hash)) == 1
}

// Checks a typed password, counting wrong ones: after a few in a row nothing
// is checked until a wait is over.
func checkPassword(p passwordFile, password string) error {
	auth.Lock()
	wait := time.Until(auth.until)
	auth.Unlock()
	if wait > 0 {
		return fail(429, "Too many wrong passwords. Wait %s and try again.", waitWords(wait))
	}
	ok := passwordMatches(p, password)
	auth.Lock()
	defer auth.Unlock()
	if ok {
		auth.fails = 0
		return nil
	}
	auth.fails++
	if auth.fails >= triesAllowed {
		w := triesWait << min(auth.fails-triesAllowed, 10)
		auth.until = time.Now().Add(min(w, triesWaitMax))
	}
	return fail(403, "That password is not right.")
}

func waitWords(d time.Duration) string {
	if d < time.Minute {
		return "half a minute"
	}
	m := int(d.Round(time.Minute) / time.Minute)
	if m == 1 {
		return "a minute"
	}
	return strconv.Itoa(m) + " minutes"
}

func setPassword(password string) (passwordFile, error) {
	if len(password) < passwordMin {
		return passwordFile{}, fail(400, "Use a password of at least %d characters.", passwordMin)
	}
	p := passwordFile{Salt: randomHex(16), Iter: passwordIter, Key: randomHex(32)}
	p.Hash = hashPassword(password, p.Salt, p.Iter)
	b, _ := json.MarshalIndent(p, "", "  ")
	if p.Hash == "" || writeAtomic(passwordPath(), b, 0o600) != nil {
		return passwordFile{}, fail(500, "The password could not be saved.")
	}
	auth.Lock()
	auth.p, auth.loaded, auth.fails, auth.until = p, true, 0, time.Time{}
	auth.Unlock()
	return p, nil
}

func removePassword() error {
	if err := os.Remove(passwordPath()); err != nil && !os.IsNotExist(err) {
		return fail(500, "The password could not be removed.")
	}
	auth.Lock()
	auth.p, auth.loaded, auth.fails, auth.until = passwordFile{}, true, 0, time.Time{}
	auth.Unlock()
	return nil
}

func sessionSign(p passwordFile, expires string) string {
	key, _ := hex.DecodeString(p.Key)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(expires))
	return hex.EncodeToString(m.Sum(nil))
}

// Remembers this browser as signed in. Lax, not Strict, so the cookie still
// comes along when Shopify sends the browser back to /auth/callback.
func startSession(w http.ResponseWriter, p passwordFile) {
	exp := strconv.FormatInt(time.Now().Add(sessionLength).Unix(), 10)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: exp + "." + sessionSign(p, exp), Path: "/",
		MaxAge: int(sessionLength / time.Second), HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func endSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// True when the app has no password, or this browser has given it.
func signedIn(r *http.Request) bool {
	p, has := savedPassword()
	if !has {
		return true
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	exp, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	t, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() >= t {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sig), []byte(sessionSign(p, exp))) == 1
}

// The sign-in and password requests. done is false when the request is not one of them.
func routeAuth(w http.ResponseWriter, r *http.Request, p []string) (done bool, err error) {
	if len(p) != 1 || (p[0] != "session" && p[0] != "password") {
		return false, nil
	}
	var in struct {
		Password string `json:"password"`
		Current  string `json:"current"`
	}
	if r.Method != "GET" {
		body, err := readBody(r)
		if err != nil {
			return true, err
		}
		if len(body) > 0 && json.Unmarshal(body, &in) != nil {
			return true, fail(400, "Bad request.")
		}
	}
	saved, has := savedPassword()
	switch {
	case p[0] == "session" && r.Method == "POST":
		if !has {
			return true, fail(400, "Label Press has no password.")
		}
		if err := checkPassword(saved, in.Password); err != nil {
			return true, err
		}
		startSession(w, saved)
	case p[0] == "session" && r.Method == "DELETE":
		endSession(w)
	case p[0] == "password" && r.Method == "PUT":
		if has {
			if !signedIn(r) {
				return true, needSignIn()
			}
			if err := checkPassword(saved, in.Current); err != nil {
				return true, currentWrong(in.Current, err)
			}
		}
		next, err := setPassword(in.Password)
		if err != nil {
			return true, err
		}
		startSession(w, next)
	case p[0] == "password" && r.Method == "DELETE":
		if !has {
			break
		}
		if !signedIn(r) {
			return true, needSignIn()
		}
		if err := checkPassword(saved, in.Current); err != nil {
			return true, currentWrong(in.Current, err)
		}
		if err := removePassword(); err != nil {
			return true, err
		}
		endSession(w)
	default:
		return true, fail(404, "Not found.")
	}
	sendJSON(w, 200, map[string]bool{"ok": true})
	return true, nil
}

func needSignIn() error { return fail(401, "Sign in to Label Press.") }

// The same refusal, worded for the Current password box in Setup.
func currentWrong(typed string, err error) error {
	if p, ok := err.(*problem); ok && p.status == 403 {
		if typed == "" {
			return fail(403, "Type the current password first.")
		}
		return fail(403, "The current password is not right.")
	}
	return err
}
