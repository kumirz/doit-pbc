// Package canonical is the PBC's vendor-neutral model: the only types the
// core is allowed to touch. Identifiers are issued by the PBC, never taken
// from a vendor system.
package canonical

import (
	"crypto/rand"
	"time"

	"github.com/oklog/ulid/v2"
)

// OrganizationID identifies an Organization: "org_<ULID>".
type OrganizationID string

// PersonID identifies a Person: "per_<ULID>".
type PersonID string

// DealID identifies a Deal: "deal_<ULID>".
type DealID string

func newULID(t time.Time) string {
	return ulid.MustNew(ulid.Timestamp(t), rand.Reader).String()
}

// NewOrganizationID issues a new Organization identifier.
func NewOrganizationID(t time.Time) OrganizationID { return OrganizationID("org_" + newULID(t)) }

// NewPersonID issues a new Person identifier.
func NewPersonID(t time.Time) PersonID { return PersonID("per_" + newULID(t)) }

// NewDealID issues a new Deal identifier.
func NewDealID(t time.Time) DealID { return DealID("deal_" + newULID(t)) }
