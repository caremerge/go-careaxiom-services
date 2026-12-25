package authentication

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"encoding/json"
	"errors"

	"github.com/umar-muneer/go-careaxiom-utilities/filetransfer"

	"golang.org/x/net/context"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	html = `<html>
            <body>
              <a href="/authenticate/login">Log in with Google</a>
            </body>
          </html>`
	baseURL         = "/authenticate"
	stateCookieName = "oauth_login"
	stateLifetime   = 10 * time.Minute
)

var oauthConfig = &oauth2.Config{}

/*Parameters authentication parameters to use this package with multiple different projects*/
type Parameters struct {
	LoginPageHTML string
	OAuthScopes   []string
	BaseURL       string
}

var parameters = Parameters{}

var adminUsername, adminPassword string

/*New set authentication parameters*/
func New(params Parameters) {
	parameters = params
	oauthConfig = &oauth2.Config{
		RedirectURL:  os.Getenv("OAUTH_REDIRECT_URL"),
		ClientID:     os.Getenv("CLIENT_ID"),
		ClientSecret: os.Getenv("CLIENT_SECRET"),
		Scopes:       parameters.OAuthScopes,
		Endpoint:     google.Endpoint,
	}
	adminUsername = os.Getenv("AUTH_ADMIN_USERNAME")
	adminPassword = os.Getenv("AUTH_ADMIN_PASSWORD")
}

type pendingLogin struct {
	binding [sha256.Size]byte
	expiry  time.Time
}

var (
	pendingMu     sync.Mutex
	pendingLogins = map[string]pendingLogin{}
)

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// beginLogin issues a single-use state and a browser binding secret. Only the
// hash of the binding is kept, so knowing the state alone is not enough to
// complete the callback.
func beginLogin() (state, binding string, err error) {
	if state, err = randomString(); err != nil {
		return "", "", err
	}
	if binding, err = randomString(); err != nil {
		return "", "", err
	}
	now := time.Now()
	pendingMu.Lock()
	defer pendingMu.Unlock()
	for s, p := range pendingLogins {
		if now.After(p.expiry) {
			delete(pendingLogins, s)
		}
	}
	pendingLogins[state] = pendingLogin{binding: sha256.Sum256([]byte(binding)), expiry: now.Add(stateLifetime)}
	return state, binding, nil
}

// finishLogin consumes the state and reports whether it was issued by
// beginLogin, has not expired, and belongs to the given binding secret.
func finishLogin(state, binding string) bool {
	if state == "" || binding == "" {
		return false
	}
	pendingMu.Lock()
	p, ok := pendingLogins[state]
	delete(pendingLogins, state)
	pendingMu.Unlock()
	if !ok || time.Now().After(p.expiry) {
		return false
	}
	sum := sha256.Sum256([]byte(binding))
	return subtle.ConstantTimeCompare(sum[:], p.binding[:]) == 1
}

func secureEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// requireAdmin checks HTTP basic credentials against AUTH_ADMIN_USERNAME and
// AUTH_ADMIN_PASSWORD. Sign-in stays disabled while either is unset.
func requireAdmin(res http.ResponseWriter, req *http.Request) bool {
	if adminUsername == "" || adminPassword == "" {
		fmt.Println("AUTH_ADMIN_USERNAME or AUTH_ADMIN_PASSWORD missing, google sign-in is disabled")
		http.Error(res, "sign-in is not configured", http.StatusServiceUnavailable)
		return false
	}
	user, pass, ok := req.BasicAuth()
	userOK := secureEqual(user, adminUsername)
	passOK := secureEqual(pass, adminPassword)
	if !ok || !userOK || !passOK {
		res.Header().Set("WWW-Authenticate", `Basic realm="careaxiom-authentication"`)
		http.Error(res, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func cookiePath() string {
	if parameters.BaseURL == "" {
		return "/"
	}
	return parameters.BaseURL
}

func isSecure(req *http.Request) bool {
	return req.TLS != nil || req.Header.Get("X-Forwarded-Proto") == "https"
}

func saveToken(token *oauth2.Token) error {
	fmt.Println("saving token to file")
	s3Folder := os.Getenv("AWS_S3_FOLDER")
	credentialFileName := os.Getenv("CREDENTIALS_FILE_NAME")

	if s3Folder == "" || credentialFileName == "" {
		return errors.New("credential file name or folder key missing")
	}
	s3Writer := &filetransfer.S3IO{
		Bucket: os.Getenv("AWS_S3_BUCKET"),
		Key:    s3Folder + "/" + credentialFileName,
	}
	writeError := json.NewEncoder(s3Writer).Encode(token)
	if writeError != nil {
		return writeError
	}
	return nil
}

func loadToken() (*oauth2.Token, error) {
	fmt.Println("loading token from file")

	s3Folder := os.Getenv("AWS_S3_FOLDER")
	credentialFileName := os.Getenv("CREDENTIALS_FILE_NAME")

	if s3Folder == "" || credentialFileName == "" {
		return nil, errors.New("credential file name or folder key missing")
	}
	s3Reader := &filetransfer.S3IO{
		Bucket: os.Getenv("AWS_S3_BUCKET"),
		// Key:    "whats-for-lunch/lunch.credentials",
		Key: s3Folder + "/" + credentialFileName,
	}
	token := &oauth2.Token{}
	decodeErr := json.NewDecoder(s3Reader).Decode(token)
	return token, decodeErr
}

/*GetClient get an http client to talk to google spreadsheets*/
func GetClient() (*http.Client, error) {
	token, err := loadToken()
	if err != nil {
		fmt.Println("error while loading token", err.Error())
		return nil, errors.New("refresh token not found, cannot proceed further")
	}
	client := oauthConfig.Client(context.Background(), token)
	fmt.Println("RT:", token.RefreshToken, ", AT:", token.AccessToken, ", Expiry:", token.Expiry)
	return client, nil
}

/*LoginHandler main controller method which redirects the browser to a page to authorize the app*/
func LoginHandler(res http.ResponseWriter, req *http.Request) {
	if !requireAdmin(res, req) {
		return
	}
	state, binding, err := beginLogin()
	if err != nil {
		fmt.Println("cannot generate oauth state", err)
		http.Error(res, "cannot start sign-in", http.StatusInternalServerError)
		return
	}
	http.SetCookie(res, &http.Cookie{
		Name:     stateCookieName,
		Value:    binding,
		Path:     cookiePath(),
		MaxAge:   int(stateLifetime / time.Second),
		HttpOnly: true,
		Secure:   isSecure(req),
		SameSite: http.SameSiteLaxMode,
	})
	url := oauthConfig.AuthCodeURL(state, oauth2.AccessTypeOffline)
	fmt.Println("redirecting to authorization page")
	http.Redirect(res, req, url, http.StatusTemporaryRedirect)
}

/*RedirectHandler this is where the google page redirects to send the token information*/
func RedirectHandler(res http.ResponseWriter, req *http.Request) {
	if !requireAdmin(res, req) {
		return
	}
	binding := ""
	if cookie, err := req.Cookie(stateCookieName); err == nil {
		binding = cookie.Value
	}
	http.SetCookie(res, &http.Cookie{
		Name:     stateCookieName,
		Value:    "",
		Path:     cookiePath(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isSecure(req),
		SameSite: http.SameSiteLaxMode,
	})
	if !finishLogin(req.FormValue("state"), binding) {
		fmt.Println("invalid state variable received")
		http.Error(res, "invalid or expired sign-in attempt", http.StatusBadRequest)
		return
	}
	token, err := oauthConfig.Exchange(context.Background(), req.FormValue("code"))
	if err != nil {
		fmt.Println("failed to receive token")
		http.Error(res, "failed to receive token", http.StatusInternalServerError)
		return
	}
	saveErr := saveToken(token)
	if saveErr != nil {
		fmt.Println(saveErr)
		http.Error(res, "cannot save token to file", http.StatusInternalServerError)
	}
}

/*BaseHandler used to launch the entire authentication process*/
func BaseHandler(res http.ResponseWriter, req *http.Request) {
	fmt.Println("printing base authentication page")
	fmt.Fprintf(res, parameters.LoginPageHTML)
}
