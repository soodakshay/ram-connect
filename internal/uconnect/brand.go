package uconnect

// Brand holds the endpoints and API keys for one brand in one market. The
// keys are the official web portal's public keys, not anything of the
// user's. The values come from py-uconnect's brands.py (Apache-2.0).
type Brand struct {
	Name string

	// Gigya (SAP Customer Data Cloud) login site.
	LoginURL    string
	LoginAPIKey string

	// TokenURL swaps a Gigya JWT for a Cognito identity.
	TokenURL   string
	CognitoURL string

	APIURL    string
	APIKey    string
	PINURL    string
	PINAPIKey string

	// BrandCode filters the vehicle list. Ram US uses "ALL".
	BrandCode string

	AWSRegion string
	Locale    string
}

// RamUS is the config the truck logs in through. It's a truck, but
// py-uconnect has no separate regional config and this one works (see
// docs/uconnect-api.md).
var RamUS = Brand{
	Name:        "RAM_US",
	LoginURL:    "https://login-us.ramtrucks.com",
	LoginAPIKey: "3_7YjzjoSb7dYtCP5-D6FhPsCciggJFvM14hNPvXN9OsIiV1ujDqa4fNltDJYnHawO",
	TokenURL:    "https://authz.sdpr-02.fcagcv.com/v2/cognito/identity/token",
	CognitoURL:  "https://cognito-identity.us-east-1.amazonaws.com/",
	APIURL:      "https://channels.sdpr-02.fcagcv.com",
	APIKey:      "OgNqp2eAv84oZvMrXPIzP8mR8a6d9bVm1aaH9LqU",
	PINURL:      "https://mfa.fcl-02.fcagcv.com",
	PINAPIKey:   "fNQO6NjR1N6W0E5A6sTzR3YY4JGbuPv48Nj9aZci",
	BrandCode:   "ALL",
	AWSRegion:   "us-east-1",
	Locale:      "en_us",
}
