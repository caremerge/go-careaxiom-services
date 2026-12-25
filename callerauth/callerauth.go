package callerauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// CallersEnv environment variable listing the API callers allowed to use the data routes.
// Entries are comma separated, each in the form email:role:sha256-hex-of-token,
// where role is either "hr" or "employee".
const CallersEnv = "API_CALLERS"

/*RoleHR role allowed to read every employee's data*/
const RoleHR = "hr"

/*RoleEmployee role allowed to read only its own data*/
const RoleEmployee = "employee"

/*Caller identity resolved from a request's bearer token*/
type Caller struct {
	Email string
	Role  string
}

/*IsHR whether the caller may read other employees' data*/
func (caller Caller) IsHR() bool {
	return caller.Role == RoleHR
}

type registeredCaller struct {
	caller    Caller
	tokenHash []byte
}

func loadCallers() []registeredCaller {
	var callers []registeredCaller
	for _, entry := range strings.Split(os.Getenv(CallersEnv), ",") {
		parts := strings.SplitN(strings.TrimSpace(entry), ":", 3)
		if len(parts) != 3 {
			continue
		}
		email, role := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		tokenHash, err := hex.DecodeString(strings.TrimSpace(parts[2]))
		if email == "" || (role != RoleHR && role != RoleEmployee) || err != nil || len(tokenHash) != sha256.Size {
			fmt.Println("ignoring malformed entry in", CallersEnv)
			continue
		}
		callers = append(callers, registeredCaller{
			caller:    Caller{Email: email, Role: role},
			tokenHash: tokenHash,
		})
	}
	return callers
}

func bearerToken(req *http.Request) string {
	header := req.Header.Get("Authorization")
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

/*Identify resolves the caller behind a request, returning false when the request carries no valid token*/
func Identify(req *http.Request) (Caller, bool) {
	token := bearerToken(req)
	if token == "" {
		return Caller{}, false
	}
	presented := sha256.Sum256([]byte(token))
	var (
		match Caller
		found bool
	)
	for _, registered := range loadCallers() {
		if subtle.ConstantTimeCompare(presented[:], registered.tokenHash) == 1 && !found {
			match, found = registered.caller, true
		}
	}
	return match, found
}

/*Authenticate resolves the caller behind a request, or responds with 401 and returns false*/
func Authenticate(res http.ResponseWriter, req *http.Request) (Caller, bool) {
	caller, ok := Identify(req)
	if !ok {
		res.Header().Set("WWW-Authenticate", `Bearer realm="careaxiom-services"`)
		http.Error(res, "unauthorized", http.StatusUnauthorized)
		return Caller{}, false
	}
	return caller, true
}
