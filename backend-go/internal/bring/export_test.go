package bring

import "net/http"

// DefaultClient is the client a zero HTTP uses.
func DefaultClient() *http.Client { return (&HTTP{}).client() }
