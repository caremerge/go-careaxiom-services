package callerauth

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

func entry(email, role, token string) string {
	sum := sha256.Sum256([]byte(token))
	return email + ":" + role + ":" + hex.EncodeToString(sum[:])
}

func requestWithAuthorization(value string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/leaves/status", nil)
	if value != "" {
		req.Header.Set("Authorization", value)
	}
	return req
}

func TestIdentify(t *testing.T) {
	t.Setenv(CallersEnv, entry("ada@example.com", RoleEmployee, "placeholder-token-a")+
		", "+entry("hr@example.com", RoleHR, "placeholder-token-hr")+
		",malformed-entry,"+entry("bob@example.com", "admin", "placeholder-token-b"))

	cases := []struct {
		name          string
		authorization string
		want          Caller
		ok            bool
	}{
		{"employee token", "Bearer placeholder-token-a", Caller{Email: "ada@example.com", Role: RoleEmployee}, true},
		{"hr token", "bearer placeholder-token-hr", Caller{Email: "hr@example.com", Role: RoleHR}, true},
		{"no header", "", Caller{}, false},
		{"unknown token", "Bearer placeholder-token-x", Caller{}, false},
		{"not a bearer token", "Basic placeholder-token-a", Caller{}, false},
		{"empty bearer", "Bearer ", Caller{}, false},
		{"token of entry with unknown role", "Bearer placeholder-token-b", Caller{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Identify(requestWithAuthorization(tc.authorization))
			if ok != tc.ok || got != tc.want {
				t.Fatalf("Identify() = %+v, %v; want %+v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestIdentifyWithoutConfiguredCallers(t *testing.T) {
	t.Setenv(CallersEnv, "")
	if _, ok := Identify(requestWithAuthorization("Bearer placeholder-token-a")); ok {
		t.Fatal("caller identified with no callers configured")
	}
}

func TestAuthenticateRejectsMissingCaller(t *testing.T) {
	t.Setenv(CallersEnv, entry("ada@example.com", RoleEmployee, "placeholder-token-a"))
	res := httptest.NewRecorder()
	if _, ok := Authenticate(res, requestWithAuthorization("")); ok {
		t.Fatal("Authenticate accepted a request without a token")
	}
	if res.Code != http.StatusUnauthorized || res.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("response = %d %v, want 401 with WWW-Authenticate", res.Code, res.Header())
	}
}
