package webui

import (
	"context"

	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
)

// nameTaskSkills fills d.Skills, which toTaskDTO copies from the bindings' saved
// skill_name. A task created through agentctl / IPC / the API with only a skill id
// saves no name, so the task page's Skill row was blank and the task list's skill
// filter offered an empty choice that could not pick those tasks. The name is read
// from the library by id; a skill that is gone (and unnamed) shows its id, as
// skill_missing does. names caches id → name for one request; it may be nil.
func (s *Server) nameTaskSkills(ctx context.Context, d *taskDTO, spec *tasksvc.Spec, names map[string]string) {
	if spec == nil || s.deps.DB == nil {
		return
	}
	for i, b := range spec.SkillBindings {
		if i >= len(d.Skills) || d.Skills[i] != "" {
			continue
		}
		n, ok := names[b.SkillID]
		if !ok {
			_ = s.deps.DB.QueryRowContext(ctx, `SELECT name FROM skills WHERE id=?`, b.SkillID).Scan(&n)
			if n == "" {
				n = b.SkillID
			}
			if names != nil {
				names[b.SkillID] = n
			}
		}
		d.Skills[i] = n
	}
}

// taskDTOFor is toTaskDTO with the skill names filled (the answer of create / save).
func (s *Server) taskDTOFor(ctx context.Context, v tasksvc.TaskView) taskDTO {
	d := toTaskDTO(v)
	s.nameTaskSkills(ctx, &d, v.Spec, nil)
	return d
}
