package nano

import "time"

// SetNow sets the clock of the gateway.
func SetNow(g *Gateway, now func() time.Time) { g.now = now }

var (
	PublicKey      = publicKey
	Account        = account
	Raw            = raw
	Representative = representative
)
