package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"matrix/internal/domain"
)

func decodeEnvelopeData[T any](t *testing.T, body []byte) T {
	t.Helper()
	var env struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode envelope failed: %v body=%s", err, string(body))
	}
	return env.Data
}

func TestAcceptanceItemsEditableSignOffAndDecision(t *testing.T) {
	srv, cookie := newCollabGovernanceTestServer(t)

	// 1. 模板与项目类型校验：CLI 模板创建 CLI 项目成功，Web 模板套 CLI 类型被拒绝。
	rec := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookie,
		`{"name":"整理工具","managed_mode":true,"project_type":"cli","template_id":"cli-tool"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cli project failed: %d %s", rec.Code, rec.Body.String())
	}
	proj := decodeEnvelopeData[domain.Project](t, rec.Body.Bytes())
	if proj.ProjectType != "cli" {
		t.Fatalf("expected cli project, got %q", proj.ProjectType)
	}
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookie,
		`{"name":"错配项目","managed_mode":true,"project_type":"cli","template_id":"crm"}`)
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("expected template/type mismatch rejection, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. 未显式提供验收标准时，按 CLI 项目形态生成默认标准（而非 Web/移动端文案）。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+proj.ID+"/requirements", cookie,
		`{"title":"整理下载目录","description":"按文件类型归档下载目录中的文件","priority":"P1","criteria":[],"start_now":false}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create requirement failed: %d %s", rec.Code, rec.Body.String())
	}
	created := decodeEnvelopeData[struct {
		Requirement domain.Requirement `json:"requirement"`
	}](t, rec.Body.Bytes())
	reqID := created.Requirement.ID

	rec = doJSONReq(t, srv, http.MethodGet, "/api/v1/requirements/"+reqID, cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get requirement failed: %d %s", rec.Code, rec.Body.String())
	}
	det := decodeEnvelopeData[struct {
		CheckItems []domain.AcceptanceCheckItem `json:"check_items"`
	}](t, rec.Body.Bytes())
	foundCLICriteria := false
	for _, it := range det.CheckItems {
		if strings.Contains(it.Title, "--help") {
			foundCLICriteria = true
		}
	}
	if !foundCLICriteria {
		t.Fatalf("expected CLI default criteria containing --help, got %+v", det.CheckItems)
	}

	// 3. 整表替换验收标准：新增、修改、排序，并保留已有条目 ID。
	rec = doJSONReq(t, srv, http.MethodPut, "/api/v1/requirements/"+reqID+"/acceptance-items", cookie,
		`{"items":[{"title":"整理后文件按类型进入对应目录"},{"title":"异常输入给出清晰中文提示"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace acceptance items failed: %d %s", rec.Code, rec.Body.String())
	}
	replaced := decodeEnvelopeData[struct {
		CheckItems []domain.AcceptanceCheckItem `json:"check_items"`
	}](t, rec.Body.Bytes())
	if len(replaced.CheckItems) != 2 || replaced.CheckItems[0].Title == "" {
		t.Fatalf("unexpected replaced items: %+v", replaced.CheckItems)
	}
	firstID := replaced.CheckItems[0].ID
	secondID := replaced.CheckItems[1].ID

	rec = doJSONReq(t, srv, http.MethodPut, "/api/v1/requirements/"+reqID+"/acceptance-items", cookie,
		`{"items":[{"id":"`+secondID+`","title":"异常输入给出清晰中文提示"},{"id":"`+firstID+`","title":"整理后文件按类型归档"},{"title":"重复执行结果一致"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reorder acceptance items failed: %d %s", rec.Code, rec.Body.String())
	}
	reordered := decodeEnvelopeData[struct {
		CheckItems []domain.AcceptanceCheckItem `json:"check_items"`
	}](t, rec.Body.Bytes())
	if len(reordered.CheckItems) != 3 || reordered.CheckItems[0].ID != secondID || reordered.CheckItems[1].ID != firstID || reordered.CheckItems[1].Title != "整理后文件按类型归档" {
		t.Fatalf("reorder did not preserve ids/titles: %+v", reordered.CheckItems)
	}

	// 无组织归属的伪造需求应被拒绝。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookie, `{"name":"空标准校验","managed_mode":true,"project_type":"cli"}`)
	emptyProj := decodeEnvelopeData[domain.Project](t, rec.Body.Bytes())
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+emptyProj.ID+"/requirements", cookie,
		`{"title":"空标准","description":"x","priority":"P1","criteria":["保留标准"],"start_now":false}`)
	req2 := decodeEnvelopeData[struct {
		Requirement domain.Requirement `json:"requirement"`
	}](t, rec.Body.Bytes()).Requirement
	rec = doJSONReq(t, srv, http.MethodPut, "/api/v1/requirements/"+req2.ID+"/acceptance-items", cookie, `{"items":[]}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected empty acceptance items to be rejected")
	}

	// 4. 进入待验收，准备一份验收报告用于验证结论落库。
	rec = doJSONReq(t, srv, http.MethodGet, "/api/v1/auth/me", cookie, "")
	orgID := decodeEnvelopeData[struct {
		OrganizationID string `json:"organization_id"`
	}](t, rec.Body.Bytes()).OrganizationID
	ctx := t.Context()
	if err := srv.repo.UpdateRequirementRuntime(ctx, orgID, reqID, domain.StatusReviewing, "", ""); err != nil {
		t.Fatalf("set reviewing: %v", err)
	}
	if _, err := srv.repo.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
		OrganizationID: orgID, RequirementID: reqID, RunID: "run-test", RoundNo: 1, Decision: "pending",
	}); err != nil {
		t.Fatalf("save report: %v", err)
	}

	// 5. 逐条签核：通过一条；不通过必须填写原因。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/acceptance-items/"+secondID+"/signoff", cookie,
		`{"verdict":"passed"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("sign off passed failed: %d %s", rec.Code, rec.Body.String())
	}
	signed := decodeEnvelopeData[struct {
		Item domain.AcceptanceCheckItem `json:"item"`
	}](t, rec.Body.Bytes())
	if signed.Item.Verdict != "passed" || !signed.Item.Confirmed || signed.Item.SignedBy == "" || signed.Item.CheckedAt == nil {
		t.Fatalf("unexpected signed item: %+v", signed.Item)
	}
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/acceptance-items/"+firstID+"/signoff", cookie,
		`{"verdict":"failed","note":""}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected failed signoff without note to be rejected")
	}
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/acceptance-items/"+firstID+"/signoff", cookie,
		`{"verdict":"failed","note":"同类文件没有合并到子目录"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("sign off failed failed: %d %s", rec.Code, rec.Body.String())
	}

	// 存在不通过项时禁止整体验收通过。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/transition", cookie,
		`{"target_status":"accepted","note":"验收"}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected accept blocked while failed criteria exist")
	}

	// 6. 驳回修改：报告记录 rejected 结论，并清空上一轮签核，避免旧签核带入新一轮。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/transition", cookie,
		`{"target_status":"developing","note":"请先修复归档问题"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject transition failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONReq(t, srv, http.MethodGet, "/api/v1/requirements/"+reqID, cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get requirement after reject failed: %d %s", rec.Code, rec.Body.String())
	}
	after := decodeEnvelopeData[struct {
		Reports    []domain.AcceptanceReport    `json:"reports"`
		CheckItems []domain.AcceptanceCheckItem `json:"check_items"`
	}](t, rec.Body.Bytes())
	if len(after.Reports) == 0 || after.Reports[0].Decision != "rejected" || after.Reports[0].ReviewNote == "" || after.Reports[0].ReviewedAt == nil {
		t.Fatalf("expected rejected decision on latest report, got %+v", after.Reports)
	}
	for _, it := range after.CheckItems {
		if it.Verdict != "pending" || it.Confirmed || it.SignedBy != "" || it.CheckedAt != nil {
			t.Fatalf("expected signoffs reset for new round, got %+v", it)
		}
	}

	// 7. 已验收后验收标准冻结不可改。
	if err := srv.repo.UpdateRequirementRuntime(ctx, orgID, reqID, domain.StatusAccepted, "", ""); err != nil {
		t.Fatalf("set accepted: %v", err)
	}
	rec = doJSONReq(t, srv, http.MethodPut, "/api/v1/requirements/"+reqID+"/acceptance-items", cookie,
		`{"items":[{"title":"尝试修改"}]}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected accepted requirement criteria to be frozen")
	}
	_ = time.Now
}
