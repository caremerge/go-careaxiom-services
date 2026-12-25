package main

import (
	"fmt"
	"net/http"

	"go-careaxiom-services/whats-for-lunch/sources/spreadsheet"
	"log"
	"os"

	"go-careaxiom-services/employee-info"
	"go-careaxiom-services/leaves"

	"github.com/umar-muneer/go-careaxiom-utilities/authentication"
)

func main() {
	fmt.Println("registering routes for all sub apps")
	authentication.New(authentication.Parameters{
		OAuthScopes: []string{"https://www.googleapis.com/auth/spreadsheets"},
		LoginPageHTML: `<html>
            					<body>
              					<a href="/authenticate/login">Authenticate Careaxiom Services API</a>
            					</body>
          					</html>`,
		BaseURL: "/authenticate",
	})
	router := newRouter()
	fmt.Println("starting server here")
	var port = ":"
	if os.Getenv("PORT") != "" {
		port += os.Getenv("PORT")
	} else {
		port += "8081"
	}
	fmt.Println("binding server on port ", port)
	log.Fatal(http.ListenAndServe(port, router))
}

func newRouter() *http.ServeMux {
	router := http.NewServeMux()
	router.HandleFunc("/authenticate", authentication.BaseHandler)
	router.HandleFunc("/authenticate/login", authentication.LoginHandler)
	router.HandleFunc("/authenticate/redirect", authentication.RedirectHandler)
	router.HandleFunc("/whats-for-lunch", spreadsheet.GetMenu)
	router.HandleFunc("/lunch/review", spreadsheet.HandleReview)
	router.HandleFunc("/leaves/status", leaves.GetLeavesStatus)
	router.HandleFunc("/leaves/cache", leaves.HandleCache)
	router.HandleFunc("/birthdays/employees", employeeInfo.GetEmployeesWithBirthdays)
	router.HandleFunc("/anniversaries/employees", employeeInfo.GetEmployeesWithWorkAnniversaries)
	return router
}
