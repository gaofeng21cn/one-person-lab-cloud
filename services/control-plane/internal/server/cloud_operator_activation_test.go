package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"opl-cloud/services/control-plane/internal/controlplane"
)

const activationFixtureBody = `{"email":"customer@example.com","password":"CorrectHorseBatteryStaple!","name":"Customer One","admission":"full_cloud_customer"}`

func activationHeaders(key string) func(http.Header) {
	return func(h http.Header) {
		h.Set("Content-Type", "application/json")
		h.Set("Idempotency-Key", key)
	}
}

// The retired browser alias has no POST handler. A stale authenticated operator
// receives 404 without reaching the internal activation writer.
func TestRetiredOperatorActivationAliasRejectsPostWithoutCreatingAccount(t *testing.T) {
	store := newMemoryTableStore()
	handler := newControlPlaneHTTPFixture(t, store)
	session := reservedOperatorSessionForTest(t, handler)
	request := httptest.NewRequest(http.MethodPost, "/api/operator/accounts", strings.NewReader(activationFixtureBody))
	addAuth(request, session)
	activationHeaders("activate-retired-alias")(request.Header)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("retired activation status=%d want 404; body=%s", response.Code, response.Body.String())
	}
	accounts, err := store.ListAccounts(t.Context(), "")
	if err != nil || customerAccounts(accounts) != 0 {
		t.Fatalf("retired activation changed accounts: accounts=%v err=%v", accounts, err)
	}
	user, found, err := store.GetUserByEmail(t.Context(), "customer@example.com", true)
	if err != nil || found {
		t.Fatalf("retired activation created a user: user=%v found=%v err=%v", user, found, err)
	}
}

// customerAccounts counts the activated customer accounts. The fixture's own
// bootstrap administrator is not an activation result.
func customerAccounts(accounts []map[string]any) int {
	count := 0
	for _, account := range accounts {
		if stringValue(account["id"]) != "acct-admin" {
			count++
		}
	}
	return count
}

// newControlPlaneHTTPFixture starts the retained Control Plane over the memory
// store. The Control Plane serves no bridge for the Console BFF any more, so
// the fixture needs no owner transport.
func newControlPlaneHTTPFixture(t *testing.T, store StateStore) http.Handler {
	t.Helper()
	service := controlplane.NewService(fakeLedgerClient{}, &fakeFabricClient{}, &testSub2APIClient{balance: 1_000_000, charges: map[string]int64{}})
	server, err := NewPersistentServer(service, store)
	if err != nil {
		t.Fatal(err)
	}
	return server
}
