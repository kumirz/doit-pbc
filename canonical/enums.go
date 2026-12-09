package canonical

// LifecycleStage is the furthest point an Organization or Person has reached
// with us. The ladder is ordered; FORMER_CUSTOMER sits off the ladder.
type LifecycleStage string

const (
	StageSubscriber         LifecycleStage = "SUBSCRIBER"
	StageProspect           LifecycleStage = "PROSPECT"
	StageMarketingQualified LifecycleStage = "MARKETING_QUALIFIED"
	StageSalesQualified     LifecycleStage = "SALES_QUALIFIED"
	StageActiveDeal         LifecycleStage = "ACTIVE_DEAL"
	StageCustomer           LifecycleStage = "CUSTOMER"
	StageAdvocate           LifecycleStage = "ADVOCATE"
	StageFormerCustomer     LifecycleStage = "FORMER_CUSTOMER"
)

var ladder = []LifecycleStage{
	StageSubscriber, StageProspect, StageMarketingQualified, StageSalesQualified,
	StageActiveDeal, StageCustomer, StageAdvocate,
}

// Rank is the stage's position on the ladder; -1 for FORMER_CUSTOMER, an
// empty stage, or an unknown value.
func (s LifecycleStage) Rank() int {
	for i, l := range ladder {
		if l == s {
			return i
		}
	}
	return -1
}

// MaxStage returns whichever stage is further along the ladder.
func MaxStage(a, b LifecycleStage) LifecycleStage {
	if b.Rank() > a.Rank() {
		return b
	}
	return a
}

// AllLifecycleStages lists every valid value, ladder order first.
func AllLifecycleStages() []LifecycleStage {
	return append(append([]LifecycleStage(nil), ladder...), StageFormerCustomer)
}

// DealStage is how far a Deal has progressed through the sales process.
type DealStage string

const (
	DealDiscovery     DealStage = "DISCOVERY"
	DealQualification DealStage = "QUALIFICATION"
	DealSolution      DealStage = "SOLUTION"
	DealProposal      DealStage = "PROPOSAL"
	DealNegotiation   DealStage = "NEGOTIATION"
	DealClosed        DealStage = "CLOSED"
	DealUnclassified  DealStage = "UNCLASSIFIED"
)

// AllDealStages lists every valid DealStage.
func AllDealStages() []DealStage {
	return []DealStage{DealDiscovery, DealQualification, DealSolution, DealProposal, DealNegotiation, DealClosed, DealUnclassified}
}

// DealOutcome says whether a Deal is still open, won or lost.
type DealOutcome string

const (
	OutcomeOpen DealOutcome = "OPEN"
	OutcomeWon  DealOutcome = "WON"
	OutcomeLost DealOutcome = "LOST"
)

// AllDealOutcomes lists every valid DealOutcome.
func AllDealOutcomes() []DealOutcome { return []DealOutcome{OutcomeOpen, OutcomeWon, OutcomeLost} }

// IndustrySector is a NAICS-style sector, deliberately coarser than either
// vendor's industry list.
type IndustrySector string

const (
	SectorAgriculture          IndustrySector = "AGRICULTURE"
	SectorMining               IndustrySector = "MINING"
	SectorUtilities            IndustrySector = "UTILITIES"
	SectorConstruction         IndustrySector = "CONSTRUCTION"
	SectorManufacturing        IndustrySector = "MANUFACTURING"
	SectorWholesale            IndustrySector = "WHOLESALE"
	SectorRetail               IndustrySector = "RETAIL"
	SectorTransportation       IndustrySector = "TRANSPORTATION"
	SectorTechnology           IndustrySector = "TECHNOLOGY"
	SectorMedia                IndustrySector = "MEDIA"
	SectorFinancialServices    IndustrySector = "FINANCIAL_SERVICES"
	SectorRealEstate           IndustrySector = "REAL_ESTATE"
	SectorProfessionalServices IndustrySector = "PROFESSIONAL_SERVICES"
	SectorEducation            IndustrySector = "EDUCATION"
	SectorHealthcare           IndustrySector = "HEALTHCARE"
	SectorHospitality          IndustrySector = "HOSPITALITY"
	SectorPublicSector         IndustrySector = "PUBLIC_SECTOR"
	SectorOther                IndustrySector = "OTHER"
)

// AllIndustrySectors lists every valid IndustrySector.
func AllIndustrySectors() []IndustrySector {
	return []IndustrySector{
		SectorAgriculture, SectorMining, SectorUtilities, SectorConstruction, SectorManufacturing,
		SectorWholesale, SectorRetail, SectorTransportation, SectorTechnology, SectorMedia,
		SectorFinancialServices, SectorRealEstate, SectorProfessionalServices, SectorEducation,
		SectorHealthcare, SectorHospitality, SectorPublicSector, SectorOther,
	}
}

// EmployeeBand is a headcount range.
type EmployeeBand string

const (
	Band1To10      EmployeeBand = "B1_10"
	Band11To50     EmployeeBand = "B11_50"
	Band51To200    EmployeeBand = "B51_200"
	Band201To1000  EmployeeBand = "B201_1000"
	Band1001To5000 EmployeeBand = "B1001_5000"
	Band5001Plus   EmployeeBand = "B5001_PLUS"
)

// AllEmployeeBands lists every valid EmployeeBand, smallest first.
func AllEmployeeBands() []EmployeeBand {
	return []EmployeeBand{Band1To10, Band11To50, Band51To200, Band201To1000, Band1001To5000, Band5001Plus}
}

// BandFor returns the band containing an exact headcount (n >= 1).
func BandFor(n int) (EmployeeBand, bool) {
	switch {
	case n < 1:
		return "", false
	case n <= 10:
		return Band1To10, true
	case n <= 50:
		return Band11To50, true
	case n <= 200:
		return Band51To200, true
	case n <= 1000:
		return Band201To1000, true
	case n <= 5000:
		return Band1001To5000, true
	default:
		return Band5001Plus, true
	}
}

// LowerBound is the smallest headcount in the band.
func (b EmployeeBand) LowerBound() int {
	return map[EmployeeBand]int{Band1To10: 1, Band11To50: 11, Band51To200: 51, Band201To1000: 201, Band1001To5000: 1001, Band5001Plus: 5001}[b]
}
