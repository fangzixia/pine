package domain

import "testing"

func TestDeriveAndNormalizeMountPath(t *testing.T) {
	cases := []struct {
		url      string
		fallback string
		want     string
	}{
		{"https://github.com/acme/shop-web.git", "", "shop-web"},
		{"git@gitlab.acme.internal:ops/shop-api.git", "", "shop-api"},
		{"https://github.com/acme/infra/", "", "infra"},
		{"", "custom-dir", "custom-dir"},
		{"", "../../escape", "repo"},
	}
	for _, tc := range cases {
		if got := DeriveRepoMountPath(tc.url, tc.fallback); got != tc.want {
			t.Fatalf("DeriveRepoMountPath(%q, %q) = %q, want %q", tc.url, tc.fallback, got, tc.want)
		}
	}
	if got := NormalizeMountPath("../etc/passwd"); got != "" {
		t.Fatalf("expected empty for traversal path, got %q", got)
	}
	if got := NormalizeMountPath("/services/api/"); got != "services/api" {
		t.Fatalf("expected services/api, got %q", got)
	}
}

func TestProjectPrimaryRepository(t *testing.T) {
	p := Project{
		Repositories: []ProjectRepository{
			{RepoURL: "https://github.com/acme/a.git", MountPath: "a", IsPrimary: false},
			{RepoURL: "https://github.com/acme/b.git", MountPath: "b", IsPrimary: true},
		},
	}
	r, ok := p.PrimaryRepository()
	if !ok || r.MountPath != "b" {
		t.Fatalf("expected primary repo b, got %+v ok=%v", r, ok)
	}
}
