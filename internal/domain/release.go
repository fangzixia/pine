package domain

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"pine/internal/timeutil"
)

// ReleaseTagLayout 是需求验收合入主分支时生成的日期时间戳版本标签格式（按平台基准时区单调递增）。
// 采用纯字母、数字与连字符组合，确保 Git 标签名、字典序与 Docker 镜像标签完全一致。
const ReleaseTagLayout = "v20060102-150405"

// ParseReleaseTagTime 解析按 ReleaseTagLayout 格式生成的验收版本标签时间。
func ParseReleaseTagTime(tag string) (time.Time, bool) {
	trimmed := strings.TrimSpace(tag)
	if len(trimmed) != len(ReleaseTagLayout) || !strings.HasPrefix(trimmed, "v") {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(ReleaseTagLayout, trimmed, timeutil.Location())
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// NextReleaseTag 生成严格大于已有日期标签的最新验收版本标签，保证最后合入主分支的功能标签号最大。
func NextReleaseTag(now time.Time, existingTags []string) string {
	if now.IsZero() {
		now = timeutil.Now()
	}
	ts := timeutil.InLocal(now).Truncate(time.Second)
	for _, raw := range existingTags {
		if parsed, ok := ParseReleaseTagTime(raw); ok && !parsed.Before(ts) {
			ts = parsed.Add(time.Second)
		}
	}
	return ts.Format(ReleaseTagLayout)
}

// CollectRequirementReleaseTags 提取需求列表中所有非空的验收版本标签。
func CollectRequirementReleaseTags(reqs []Requirement) []string {
	tags := make([]string, 0, len(reqs))
	for _, r := range reqs {
		if tag := strings.TrimSpace(r.ReleaseTag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

// CompareReleaseTagRequirements 按验收版本标签从新到旧（降序）比较两条已验收需求。
// 日期格式标签始终排在历史旧格式标签之前，确保最新合入的功能位列首位。
func CompareReleaseTagRequirements(a, b Requirement) int {
	aTag := strings.TrimSpace(a.ReleaseTag)
	bTag := strings.TrimSpace(b.ReleaseTag)
	aTime, aDate := ParseReleaseTagTime(aTag)
	bTime, bDate := ParseReleaseTagTime(bTag)
	if aDate && bDate {
		if !aTime.Equal(bTime) {
			if bTime.After(aTime) {
				return 1
			}
			return -1
		}
	} else if aDate != bDate {
		if aDate {
			return -1
		}
		return 1
	}
	atA := requirementAcceptedTime(a)
	atB := requirementAcceptedTime(b)
	if !atA.Equal(atB) {
		if atB.After(atA) {
			return 1
		}
		return -1
	}
	if c := cmp.Compare(bTag, aTag); c != 0 {
		return c
	}
	return cmp.Compare(b.SeqNumber, a.SeqNumber)
}

// AcceptedReleaseTagRequirements 返回所有已验收且持有版本标签的需求（按标签从新到旧去重排列）。
func AcceptedReleaseTagRequirements(reqs []Requirement) []Requirement {
	candidates := make([]Requirement, 0, len(reqs))
	for _, r := range reqs {
		if r.Status != StatusAccepted || strings.TrimSpace(r.ReleaseTag) == "" {
			continue
		}
		candidates = append(candidates, r)
	}
	slices.SortFunc(candidates, CompareReleaseTagRequirements)
	out := make([]Requirement, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, r := range candidates {
		tag := strings.TrimSpace(r.ReleaseTag)
		if _, exists := seen[tag]; exists {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, r)
	}
	return out
}

// FindRequirementByReleaseTag 按验收版本标签查找对应的已验收需求。
func FindRequirementByReleaseTag(reqs []Requirement, tag string) (*Requirement, bool) {
	target := strings.TrimSpace(tag)
	if target == "" {
		return nil, false
	}
	for _, r := range AcceptedReleaseTagRequirements(reqs) {
		if strings.TrimSpace(r.ReleaseTag) == target {
			matched := r
			return &matched, true
		}
	}
	return nil, false
}

// IsRequirementAtOrBeforeTag 判断已验收需求 r 是否已包含在 tagReq 对应的验收标签代码快照中。
func IsRequirementAtOrBeforeTag(r, tagReq Requirement) bool {
	if r.ID == tagReq.ID {
		return true
	}
	tagTime, tagDate := ParseReleaseTagTime(tagReq.ReleaseTag)
	rTime, rDate := ParseReleaseTagTime(r.ReleaseTag)
	if tagDate && rDate {
		return !rTime.After(tagTime)
	}
	if !tagDate && rDate {
		return false
	}
	return !requirementAcceptedTime(r).After(requirementAcceptedTime(tagReq))
}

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

func isRequirementIncludedInDeployment(r Requirement, effective *Deployment, projectReqs []Requirement) bool {
	if effective == nil {
		return false
	}
	if tagReq, ok := FindRequirementByReleaseTag(projectReqs, effective.VersionTag); ok {
		return IsRequirementAtOrBeforeTag(r, *tagReq)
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
		if isRequirementIncludedInDeployment(r, effective, reqs) {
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

	if active != nil && isRequirementIncludedInDeployment(req, effective, projectReqs) {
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
		if isRequirementIncludedInDeployment(req, running, projectReqs) {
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
