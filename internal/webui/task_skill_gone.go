package webui

import (
	"context"
	"strconv"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// taskSkillMissing names what a task's next run would find gone: for a skill task the
// bound skills whose skill (or pinned version) no longer exists, for a workflow task
// the skill steps of the workflow version it runs that bind one (step name, or id).
// The check is the one a run's ResolveBindings makes (skillGone); a run is refused
// and a scheduled one pauses on its first firing, so the list and the detail page say
// so before that. A task already paused for this, bindings that do not validate and a
// gone workflow / version carry nothing (the pause notice, the run error and the
// detail page cover those). seen caches skill@version and workflow@version lookups
// for one request; it may be nil.
func (s *Server) taskSkillMissing(ctx context.Context, d taskDTO, spec *tasksvc.Spec, seen map[string]bool, steps map[string][]string) []string {
	if s.deps.DB == nil || spec == nil || (d.Status == "paused" && d.PauseKind == tasksvc.PauseSkill) {
		return nil
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	if spec.WorkflowID != "" {
		if s.deps.Workflows == nil {
			return nil
		}
		key := spec.WorkflowID + "@" + strconv.Itoa(spec.WorkflowVersion)
		if out, ok := steps[key]; ok {
			return out
		}
		var out []string
		if w, err := s.deps.Workflows.GetVersion(ctx, spec.WorkflowID, spec.WorkflowVersion); err == nil {
			gone := map[string]bool{}
			for _, id := range s.workflowSkillMissing(ctx, w.Definition, seen) {
				gone[id] = true
			}
			for _, n := range w.Definition.Nodes {
				if gone[n.ID] {
					name := n.Name
					if name == "" {
						name = n.ID
					}
					out = append(out, name)
				}
			}
		}
		if steps != nil {
			steps[key] = out
		}
		return out
	}
	bs, err := tasksvc.NormalizeBindings(spec.SkillBindings)
	if err != nil {
		return nil
	}
	var out []string
	for _, b := range bs {
		if s.skillGone(ctx, seen, b.SkillID, b.VersionID) { // follow → "" = current
			name := b.SkillName
			if name == "" {
				name = b.SkillID
			}
			out = append(out, name)
		}
	}
	return out
}
