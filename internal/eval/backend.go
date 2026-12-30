package eval

import (
	"context"
	"log/slog"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/docs"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/standin"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// backendVersion is the version that the server and the client of the evaluation go by.
const backendVersion = "eval"

// The catalog and the docs are read once, as they are the same every time and reading them takes a
// while.
var (
	loadCatalog = sync.OnceValues(catalog.Default)
	loadDocs    = sync.OnceValues(docs.Load)
)

// backend is what the server of this repository talks to during an evaluation: stand-ins for the
// services of Permit, which answer from the invented world.
type backend struct {
	services *standin.Services
	api      *permitapi.Client
	pdp      *permitapi.PDP
	catalog  *catalog.Catalog
}

// startBackend starts the stand-ins and gives the server an API key of the whole organization, as
// cmd/permit-mcp would be started with one. close stops them.
func startBackend() (*backend, error) {
	operations, err := loadCatalog()
	if err != nil {
		return nil, err
	}
	services := standin.Start()
	key := services.GiveServerKey(Organization.ID, "", "")
	// A caller names a project and an environment by key or by id.
	for _, project := range Projects {
		for _, environment := range project.Environments {
			for _, p := range []string{project.Key, project.ID} {
				for _, e := range []string{environment.Key, environment.ID} {
					services.GiveEnvironmentKey(Organization.ID, p, e)
				}
			}
		}
	}
	services.Otherwise(invented(operations))
	api, pdp, err := services.APIKeyClients(key)
	if err != nil {
		services.Close()
		return nil, err
	}
	return &backend{services: services, api: api, pdp: pdp, catalog: operations}, nil
}

func (b *backend) close() { b.services.Close() }

// offer is what the servers of a surface have that those of another one do not.
type offer struct {
	// docs are the pages that the docs tools find. When it is nil they find none.
	docs *docs.Index
	// changes is what the tools need that change something. When it is nil there are none of them.
	changes *tools.Changes
}

// connect returns a client of a server of its own, as a server limits how often a caller may call,
// and a function that closes both. The server logs nothing.
func (b *backend) connect(ctx context.Context, has offer) (*mcp.ClientSession, func(), error) {
	deps := tools.Deps{
		API: b.api, PDP: b.pdp, APIKey: true, Catalog: b.catalog, Docs: has.docs,
		Changes: has.changes,
	}
	s := server.New(backendVersion, deps, slog.New(slog.DiscardHandler))
	serverEnd, clientEnd := mcp.NewInMemoryTransports()
	serving, err := s.Connect(ctx, serverEnd, nil)
	if err != nil {
		return nil, nil, err
	}
	client := mcp.NewClient(
		&mcp.Implementation{Name: "permit-mcp-eval", Version: backendVersion}, nil)
	session, err := client.Connect(ctx, clientEnd, nil)
	if err != nil {
		_ = serving.Close()
		return nil, nil, err
	}
	return session, func() {
		_ = session.Close()
		_ = serving.Wait()
	}, nil
}
