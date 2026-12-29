//go:build integration

package execution

import (
	"testing"
	"yobo/server/internal/secrets/secretstest"

	"yobo/server/internal/loomxaccount"
)

// The LoomX Account repository runs this entry against its disposable issuer.
func TestLoomxAccountIssuerContract(t *testing.T) {
	loomxaccount.VerifyIssuerContract(t, secretstest.NewStore())
}
