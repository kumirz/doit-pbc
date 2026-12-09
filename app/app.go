// Package app wires the slice together: the SQLite store, the core
// processor and dispatcher, and the Salesforce and HubSpot adapters
// pointed at in-process fakes. It is the only package that knows both the
// core and the adapters.
package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/adapters/salesforce"
	"doit-pbc/canonical"
	"doit-pbc/clock"
	"doit-pbc/core"
	"doit-pbc/ports"
	"doit-pbc/store"
)

// DefaultPolicy is DESIGN §2's ownership table for Organizations.
func DefaultPolicy() core.Policy {
	sf, hs := canonical.SystemID(salesforce.System), canonical.SystemID(hubspot.System)
	owned := core.Rule{Kind: core.OwnedBy, Owner: sf, PropagateTo: []canonical.SystemID{hs}}
	// Industry is owned by Salesforce but never written to HubSpot: a sector
	// cannot be expanded back to one of HubSpot's ~150 values (DESIGN A.2),
	// so HubSpot's own value is left alone and its edits are only rejected.
	ownedKept := core.Rule{Kind: core.OwnedBy, Owner: sf}
	fill := core.Rule{Kind: core.FillIfEmpty, Owner: sf, Secondary: hs, PropagateTo: []canonical.SystemID{sf}}
	return core.Policy{
		Fields: map[canonical.Field]core.Rule{
			canonical.FieldName:           owned,
			canonical.FieldPrimaryDomain:  owned,
			canonical.FieldIndustrySector: ownedKept,
			canonical.FieldEmployeeBand:   fill,
			canonical.FieldCountryCode:    fill,
		},
		MarketingSource:  hs,
		MarketingCap:     canonical.StageSalesQualified,
		LifecycleTargets: []canonical.SystemID{hs},
	}
}

// App is the running slice.
type App struct {
	Store        *store.Store
	Processor    *core.Processor
	Dispatcher   *core.Dispatcher
	SF           *salesforce.FakeOrg
	HS           *hubspot.FakeAPI
	SFTranslator salesforce.Translator
	HSTranslator hubspot.Translator
	clk          clock.Clock
}

// Options configure New. Zero values get defaults.
type Options struct {
	DBPath      string
	Clock       clock.Clock
	HTTPTimeout time.Duration
	Log         *slog.Logger
	Backoff     *core.Backoff
}

// New opens the store and starts the fake vendors.
func New(o Options) (*App, error) {
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.HTTPTimeout == 0 {
		o.HTTPTimeout = 10 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	b := core.DefaultBackoff()
	if o.Backoff != nil {
		b = *o.Backoff
	}
	st, err := store.Open(o.DBPath)
	if err != nil {
		return nil, err
	}
	hs := hubspot.NewFakeAPI()
	hs.Now = o.Clock.Now
	sf := salesforce.NewFakeOrg()
	httpc := &http.Client{Timeout: o.HTTPTimeout}
	writers := []ports.Writer{
		salesforce.Writer{Org: sf},
		hubspot.Writer{BaseURL: hs.URL(), HTTP: httpc},
	}
	return &App{
		Store:        st,
		Processor:    core.NewProcessor(st, DefaultPolicy(), o.Clock, o.Log),
		Dispatcher:   core.NewDispatcher(st, writers, b, o.Clock, o.Log),
		SF:           sf,
		HS:           hs,
		SFTranslator: salesforce.Translator{Reader: sf, DefaultCurrency: "USD"},
		HSTranslator: hubspot.Translator{API: hubspot.Client{BaseURL: hs.URL(), HTTP: httpc}},
		clk:          o.Clock,
	}, nil
}

// Close stops the fakes and closes the store.
func (a *App) Close() {
	a.HS.Close()
	_ = a.Store.Close()
}

// Ingest runs a source and hands each change to the processor.
func (a *App) Ingest(ctx context.Context, src ports.Source) error {
	return src.Run(ctx, func(c canonical.SourceChange) error {
		_, err := a.Processor.Handle(ctx, c)
		return err
	})
}

// Drain delivers writes until none is due now, for at most maxRounds.
func (a *App) Drain(ctx context.Context, maxRounds int) error {
	for i := 0; i < maxRounds; i++ {
		due, err := a.Store.DueWrites(ctx, a.clk.Now(), 1)
		if err != nil || len(due) == 0 {
			return err
		}
		if _, err := a.Dispatcher.RunOnce(ctx); err != nil {
			return err
		}
	}
	return nil
}

// EchoBack delivers the webhooks HubSpot queued for the PBC's own writes,
// as a subscribed app would receive them.
func (a *App) EchoBack(ctx context.Context) error {
	return a.Ingest(ctx, hubspot.WebhookSource{Events: a.HS.Webhooks(), Translator: a.HSTranslator})
}
