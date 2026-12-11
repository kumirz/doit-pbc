package canonical

import "time"

// Money is an amount in minor units (cents) of an ISO 4217 currency.
type Money struct {
	Currency   string `json:"currency"`
	MinorUnits int64  `json:"minorUnits"`
}

// Date is a calendar date, "YYYY-MM-DD".
type Date string

// DateOf formats a time as a Date (UTC).
func DateOf(t time.Time) Date { return Date(t.UTC().Format("2006-01-02")) }

// Extensions holds vendor-specific values with no canonical meaning,
// namespaced by system. Core logic never reads it.
type Extensions map[string]map[string]any

// Set stores a value under a namespace, creating the namespace if needed.
func (e Extensions) Set(ns, key string, v any) {
	if e[ns] == nil {
		e[ns] = map[string]any{}
	}
	e[ns][key] = v
}

// Organization is a company or institution we market to, sell to or serve.
type Organization struct {
	ID             OrganizationID  `json:"id"`
	Name           string          `json:"name"`
	PrimaryDomain  *string         `json:"primaryDomain,omitempty"`
	IndustrySector *IndustrySector `json:"industrySector,omitempty"`
	EmployeeBand   *EmployeeBand   `json:"employeeBand,omitempty"`
	CountryCode    *string         `json:"countryCode,omitempty"`
	LifecycleStage LifecycleStage  `json:"lifecycleStage"`
	Extensions     Extensions      `json:"extensions,omitempty"`
}

// Person is an individual we have contact details for.
type Person struct {
	ID             PersonID        `json:"id"`
	Email          string          `json:"email"`
	GivenName      *string         `json:"givenName,omitempty"`
	FamilyName     *string         `json:"familyName,omitempty"`
	JobTitle       *string         `json:"jobTitle,omitempty"`
	Phone          *string         `json:"phone,omitempty"`
	OrganizationID *OrganizationID `json:"organizationId,omitempty"`
	LifecycleStage LifecycleStage  `json:"lifecycleStage"`
	Extensions     Extensions      `json:"extensions,omitempty"`
}

// Deal is a specific commercial opportunity with one Organization.
type Deal struct {
	ID                DealID         `json:"id"`
	OrganizationID    OrganizationID `json:"organizationId"`
	Name              string         `json:"name"`
	Amount            *Money         `json:"amount,omitempty"`
	Stage             DealStage      `json:"stage"`
	Outcome           DealOutcome    `json:"outcome"`
	ExpectedCloseDate *Date          `json:"expectedCloseDate,omitempty"`
	ClosedOn          *Date          `json:"closedOn,omitempty"`
	Extensions        Extensions     `json:"extensions,omitempty"`
}

// minorExponents lists the ISO 4217 currencies whose minor unit is not a
// hundredth: zero-decimal and three-decimal currencies.
var minorExponents = map[string]int{
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0,
	"RWF": 0, "UGX": 0, "UYI": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
}

// MinorUnitExponent is how many decimal places a currency's minor unit has
// (ISO 4217): 2 unless listed otherwise.
func MinorUnitExponent(currency string) int {
	if e, ok := minorExponents[currency]; ok {
		return e
	}
	return 2
}
