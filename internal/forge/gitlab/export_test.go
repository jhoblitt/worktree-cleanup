package gitlab

import "net/http"

// MaxInFlight caps the requests in flight to one host.
const MaxInFlight = maxInFlight

// HTTPClientFor returns the HTTP client c sends host's requests with.
func (c *Client) HTTPClientFor(host string) (*http.Client, error) {
	api, err := c.api(host)
	if err != nil {
		return nil, err
	}
	return api.HTTPClient(), nil
}
