package domain

import (
	"cmp"
	"slices"
	"time"
)

// RequirementReleaseInfo 描述已验收合入需求相对于项目当前线上生效版本的派生发布状态。
// 发布生命周期独立归属项目级 Deployment，不回写需求自身状态机。
type RequirementReleaseInfo struct {
	State             string     `json:"state"`                        // unreleased | deploying | deployed
	ActiveVersionTag  string     `json:"active_version_tag,omitempty"` // 当前线上生效或正在发布中的版本号
	DeploymentID      string     `json:"deployment_id,omitempty"`      // 关联的部署记录 ID
	DeployedAt        *time.Time `json:"deployed_at,omitempty"`        // 线上版本发布完成时间
	PendingTotalCount int        `json:"pending_total_count"`          // 当前项目已合入待发布需求总数
}

// ActiveProjectDeployment 返回项目最新一条线上生效（active / succeeded）的部署记录。
func ActiveProjectDeployment(deps []Deployment) *Deployment {
	var best *Deployment
	for i := range deps {
		d := &deps[i]
		if d.Status != "active" && d.Status != "succeeded" {
			continue
		}
		if best == nil || d.CreatedAt.After(best.CreatedAt) {
			best = d
		}
	}
	return best
}

// RunningProjectDeployment 返回项目当前正在执行中的部署记录（若有）。
func RunningProjectDeployment(deps []Deployment) *Deployment {
	var best *Deployment
	for i := range deps {
		d := &deps[i]
		if d.Status != "deploying" && d.Status != "building" && d.Status != "health_checking" && d.Status != "queued" {
			continue
		}
		if best == nil || d.CreatedAt.After(best.CreatedAt) {
			best = d
		}
	}
	return best
}

// ResolveEffectiveDeployment 追溯回滚链，定位当前线上生效版本对应的真实代码基准部署记录。
func ResolveEffectiveDeployment(active *Deployment, deps []Deployment) *Deployment {
	if active == nil {
		return nil
	}
	byID := make(map[string]*Deployment, len(deps))
	for i := range deps {
		byID[deps[i].ID] = &deps[i]
	}
	cur := active
	visited := map[string]bool{cur.ID: true}
	for cur.PreviousDeploymentID != "" {
		next, ok := byID[cur.PreviousDeploymentID]
		if !ok || visited[next.ID] {
			break
		}
		visited[next.ID] = true
		cur = next
	}
	return cur
}

func deploymentCutoffTime(d *Deployment) time.Time {
	if d.StartedAt != nil && !d.StartedAt.IsZero() {
		return *d.StartedAt
	}
	return d.CreatedAt
}

func requirementAcceptedTime(r Requirement) time.Time {
	if r.AcceptedAt != nil && !r.AcceptedAt.IsZero() {
		return *r.AcceptedAt
	}
	return r.UpdatedAt
}

func isRequirementIncludedInDeployment(r Requirement, effective *Deployment) bool {
	if effective == nil {
		return false
	}
	if slices.Contains(effective.RequirementIDs, r.ID) {
		// 若需求在包含进历史版本之后又发起了新一轮优化并重新验收，以最新 accepted_at 为准。
		cutoff := deploymentCutoffTime(effective)
		accAt := requirementAcceptedTime(r)
		if !accAt.After(cutoff) {
			return true
		}
		// 兼容旧迁移数据中 accepted_at 回填自 deployed_at（略晚于 started_at 但早于 finished_at）的情况。
		if effective.FinishedAt != nil && !accAt.After(*effective.FinishedAt) {
			return true
		}
		return false
	}
	cutoff := deploymentCutoffTime(effective)
	return !requirementAcceptedTime(r).After(cutoff)
}

// PendingReleaseRequirements 计算当前项目所有已合入主分支、尚未包含在当前线上生效版本中的待发布需求（按编号升序）。
func PendingReleaseRequirements(reqs []Requirement, deps []Deployment) []Requirement {
	active := ActiveProjectDeployment(deps)
	effective := ResolveEffectiveDeployment(active, deps)

	out := make([]Requirement, 0)
	for _, r := range reqs {
		if r.Status != StatusAccepted {
			continue
		}
		if isRequirementIncludedInDeployment(r, effective) {
			continue
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Requirement) int {
		return cmp.Compare(a.SeqNumber, b.SeqNumber)
	})
	return out
}

// ResolveRequirementReleaseInfo 根据项目全部需求与部署记录，派生单个已合入需求的当前线上发布状态。
func ResolveRequirementReleaseInfo(req Requirement, projectReqs []Requirement, deps []Deployment) *RequirementReleaseInfo {
	if req.Status != StatusAccepted {
		return nil
	}
	active := ActiveProjectDeployment(deps)
	effective := ResolveEffectiveDeployment(active, deps)
	pending := PendingReleaseRequirements(projectReqs, deps)

	if active != nil && isRequirementIncludedInDeployment(req, effective) {
		deployedAt := active.FinishedAt
		if deployedAt == nil {
			t := active.CreatedAt
			deployedAt = &t
		}
		return &RequirementReleaseInfo{
			State:             "deployed",
			ActiveVersionTag:  active.VersionTag,
			DeploymentID:      active.ID,
			DeployedAt:        deployedAt,
			PendingTotalCount: len(pending),
		}
	}

	if running := RunningProjectDeployment(deps); running != nil {
		if slices.Contains(running.RequirementIDs, req.ID) || !requirementAcceptedTime(req).After(deploymentCutoffTime(running)) {
			return &RequirementReleaseInfo{
				State:             "deploying",
				ActiveVersionTag:  running.VersionTag,
				DeploymentID:      running.ID,
				PendingTotalCount: len(pending),
			}
		}
	}

	return &RequirementReleaseInfo{
		State:             "unreleased",
		PendingTotalCount: len(pending),
	}
}
