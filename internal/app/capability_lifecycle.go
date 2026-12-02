package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/capability"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

// capabilitySourceRefetchable: "update" can fetch this source again. Bundles
// and local folders have to be imported again by the owner.
func capabilitySourceRefetchable(kind string) bool {
	return kind == "git" || kind == "registry" || kind == "curated-remote" || kind == "curated-binary"
}

// missingCapabilitySnapshots lists installed extensions whose current version
// has no files on this computer (restored from a backup made before snapshots
// were included). Each one fails Verify on every use until reinstalled.
func (a *App) missingCapabilitySnapshots(ctx context.Context) ([]webui.MissingCapability, error) {
	list, err := a.caps().List(ctx)
	if err != nil {
		return nil, err
	}
	out := []webui.MissingCapability{}
	for _, r := range list {
		if !r.FilesMissing {
			continue
		}
		title := r.Title
		if title == "" {
			title = r.ID
		}
		out = append(out, webui.MissingCapability{ID: r.ID, Title: title, SourceKind: r.Lock.Source.Kind, Refetchable: capabilitySourceRefetchable(r.Lock.Source.Kind)})
	}
	return out, nil
}

func (a *App) capabilityLifecycleRequest(ctx context.Context, action string, r webui.CapabilityRequest) (any, error) {
	switch action {
	case "gc":
		if !r.Reviewed {
			return nil, capError(400, "review_required", "confirm old snapshot cleanup")
		}
		return a.caps().GC(ctx, r.CapabilityID, "ui")
	case "versions":
		v, e := a.caps().Versions(ctx, r.CapabilityID)
		return map[string]any{"versions": v}, e
	case "events":
		v, e := a.caps().Events(ctx, r.CapabilityID)
		return map[string]any{"events": v}, e
	case "export":
		if r.VersionID == "" {
			current, err := a.caps().Get(ctx, r.CapabilityID)
			if err != nil {
				return nil, err
			}
			r.VersionID = current.VersionID
		}
		return a.caps().ExportBundle(ctx, r.CapabilityID, r.VersionID)
	case "rollback":
		return a.caps().Rollback(ctx, r.CapabilityID, r.VersionID, "ui")
	case "uninstall":
		result, e := a.caps().UninstallWithReport(ctx, r.CapabilityID, "ui")
		if errors.Is(e, capability.ErrReferenced) {
			return nil, capError(409, "referenced", "remove capability bindings before uninstalling")
		}
		return result, e
	case "update":
		if _, e := a.chatSession(ctx, r.SessionID); e != nil {
			return nil, e
		}
		old, e := a.caps().Get(ctx, r.CapabilityID)
		if e != nil {
			return nil, e
		}
		if !capabilitySourceRefetchable(old.Lock.Source.Kind) {
			return nil, capError(400, "manual_update", "this source must be imported again")
		}
		// Re-fetch the registered source's current ref, never the inspection cache.
		requires := capability.Requirements{}
		source := old.Lock.Source
		if source.Kind == "git" && source.Ref != source.Commit {
			source.Commit = ""
		}
		if old.Lock.Source.Registry != nil {
			for _, entry := range capability.Catalog() {
				if entry.ID == old.Lock.Source.Registry.Entry {
					requires = entry.Requires
					if source.Kind == "curated-remote" || source.Kind == "curated-binary" {
						source = entry.Source
					}
				}
			}
		}
		var next capability.Lock
		if old.Lock.Source.Kind == "registry" {
			if old.Lock.Source.Registry == nil || old.Lock.Source.Registry.Name != "mcp-registry" {
				return nil, capError(400, "invalid_source", "unknown registry source")
			}
			next, e = a.inspectCapabilityRegistry(ctx, capabilityRegistryPrefix+old.Lock.Source.Registry.Entry)
		} else {
			next, e = a.inspectCapabilityAtSource(ctx, source, requires)
		}
		if e != nil {
			return nil, e
		}
		if next.ID != old.ID {
			return nil, capError(409, "source_changed", "source no longer identifies the same capability")
		}
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		e = a.resolveCapabilityDependencies(checkCtx, &next, true)
		cancel()
		if e != nil {
			return nil, e
		}
		files, e := a.readCapabilitySnapshot(ctx, next.Source)
		if e != nil {
			return nil, e
		}
		p, diff, e := a.caps().CreateUpdateProposal(ctx, r.SessionID, "", next, files)
		if e != nil {
			return nil, e
		}
		return struct {
			capabilityProposalView
			Diff capability.Diff `json:"diff"`
		}{proposalView(p), diff}, nil
	case "import":
		if _, e := a.chatSession(ctx, r.SessionID); e != nil {
			return nil, e
		}
		lock, files, e := capability.ParseBundle(r.Bundle)
		if e != nil {
			return nil, capError(400, "invalid_bundle", e.Error())
		}
		current, getErr := a.caps().Get(ctx, lock.ID)
		installed := getErr == nil
		if installed {
			if e = importAsUpdateAllowed(current, lock, a.caps().SnapshotMissing(current.ID, current.VersionID)); e != nil {
				return nil, e
			}
		}
		lock.Source.Kind = "bundle"
		lock.Scan, e = scanCapabilitySource(lock.Source, files)
		if e != nil {
			return nil, e
		}
		if e = capability.ValidatePermissions(lock); e != nil {
			return nil, e
		}
		if e = a.resolveCapabilityDependencies(ctx, &lock, true); e != nil {
			return nil, e
		}
		if installed {
			p, diff, e := a.importBundleUpdateProposal(ctx, r.SessionID, lock, files)
			if e != nil {
				return nil, e
			}
			a.pruneImportedSnapshotsLogged(context.WithoutCancel(ctx))
			return struct {
				capabilityProposalView
				Diff capability.Diff `json:"diff"`
			}{proposalView(p), diff}, nil
		}
		p, e := a.importBundleProposal(ctx, r.SessionID, lock, files)
		if e != nil {
			return nil, e
		}
		// Expired or abandoned imports go on the next import, not only at startup.
		a.pruneImportedSnapshotsLogged(context.WithoutCancel(ctx))
		return proposalView(p), nil
	}
	return nil, capError(400, "unsupported", "unsupported lifecycle action")
}

// importBundleProposal writes the review copy and its proposal row under
// importMu, so a concurrent prune never sees the copy without its proposal.
func (a *App) importBundleProposal(ctx context.Context, sessionID string, lock capability.Lock, files map[string][]byte) (capability.Proposal, error) {
	a.capState.importMu.Lock()
	defer a.capState.importMu.Unlock()
	if e := a.cacheImportedSnapshot(lock.FilesSHA256, files); e != nil {
		return capability.Proposal{}, e
	}
	// A failed insert leaves the copy for the next prune: another pending
	// proposal may share the same snapshot hash.
	return a.caps().CreateProposal(ctx, capability.Proposal{SessionID: sessionID, Kind: "install", Lock: lock})
}

// importAsUpdateAllowed: importing a bundle whose ID is already installed is
// the update path for extensions that came from a bundle (no source to fetch
// again) and the repair path for any extension whose current files are gone.
// Before, both answered 409 and the only way out was uninstalling, which first
// needs every binding removed. A source-installed extension with its files in
// place keeps updating from that source; re-importing an identical snapshot
// that is still on disk changes nothing.
func importAsUpdateAllowed(current capability.Record, next capability.Lock, filesMissing bool) error {
	if filesMissing {
		return nil
	}
	if current.Lock.Source.Kind != "bundle" {
		return capError(409, "already_installed", "capability already installed from its source; check for updates instead")
	}
	if current.Lock.FilesSHA256 == next.FilesSHA256 && sameJSON(current.Lock.Permissions, next.Permissions) && sameJSON(current.Lock.Requires, next.Requires) {
		return capError(409, "same_version", "this bundle is the version already installed")
	}
	return nil
}

func sameJSON(a, b any) bool {
	x, e1 := json.Marshal(a)
	y, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && string(x) == string(y)
}

// importBundleUpdateProposal is importBundleProposal for an installed
// extension: the review copy plus an update proposal frozen on the current
// version, so confirming goes through the same diff review as other updates.
func (a *App) importBundleUpdateProposal(ctx context.Context, sessionID string, lock capability.Lock, files map[string][]byte) (capability.Proposal, capability.Diff, error) {
	a.capState.importMu.Lock()
	defer a.capState.importMu.Unlock()
	if e := a.cacheImportedSnapshot(lock.FilesSHA256, files); e != nil {
		return capability.Proposal{}, capability.Diff{}, e
	}
	return a.caps().CreateUpdateProposal(ctx, sessionID, "", lock, files)
}
func (a *App) cacheImportedSnapshot(hash string, files map[string][]byte) error {
	if !capabilitySHA256.MatchString(hash) {
		return errors.New("invalid snapshot hash")
	}
	dir := filepath.Join(a.Cfg.DataDir, "cache", "capability-imports")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	raw, e := json.Marshal(files)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(dir, ".stage-")
	if e != nil {
		return e
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, e = tmp.Write(raw); e != nil {
		tmp.Close()
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	return os.Rename(name, filepath.Join(dir, hash+".json"))
}
func (a *App) readImportedSnapshot(hash string) (map[string][]byte, error) {
	if !capabilitySHA256.MatchString(hash) {
		return nil, errors.New("invalid snapshot hash")
	}
	raw, e := os.ReadFile(filepath.Join(a.Cfg.DataDir, "cache", "capability-imports", hash+".json"))
	if e != nil {
		return nil, e
	}
	if len(raw) > 96<<20 {
		return nil, errors.New("imported snapshot too large")
	}
	files := map[string][]byte{}
	if e = json.Unmarshal(raw, &files); e != nil {
		return nil, e
	}
	_, got, e := capability.HashFiles(files)
	if e != nil {
		return nil, e
	}
	if got != hash {
		return nil, errors.New("imported snapshot changed")
	}
	return files, nil
}
