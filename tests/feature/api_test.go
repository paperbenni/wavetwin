package feature_test

import (
	"testing"

	"app/tests"
)

func TestTheAPIVersionDemoRouteIsRemovedAndAPIGroupIsGated(t *testing.T) {
	client := tests.New(t)

	unauth := client.GetJSON("/api/version")
	unauth.AssertUnauthorized()
	unauth.AssertJSONPath("message", "Unauthorized")

	login(t, client)
	client.GetJSON("/api/version").AssertNotFound().AssertJSONPath("message", "Not Found")
}
