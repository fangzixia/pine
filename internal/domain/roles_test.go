package domain

import "testing"

func TestRoleRankAndIsOrgRole(t *testing.T) {
	cases := []struct {
		role string
		rank int
		ok   bool
	}{
		{"owner", 3, true},
		{"ADMIN", 2, true},
		{" member ", 1, true},
		{"guest", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		if got := RoleRank(tc.role); got != tc.rank {
			t.Fatalf("RoleRank(%q) = %d, want %d", tc.role, got, tc.rank)
		}
		if got := IsOrgRole(tc.role); got != tc.ok {
			t.Fatalf("IsOrgRole(%q) = %v, want %v", tc.role, got, tc.ok)
		}
	}
}

func TestCanManageMember(t *testing.T) {
	cases := []struct {
		actor, target string
		want          bool
	}{
		{"owner", "owner", true},
		{"owner", "admin", true},
		{"owner", "member", true},
		{"admin", "member", true},
		{"admin", "admin", false},
		{"admin", "owner", false},
		{"member", "member", false},
		{"member", "admin", false},
		{"owner", "guest", false},
		{"guest", "member", false},
	}
	for _, tc := range cases {
		if got := CanManageMember(tc.actor, tc.target); got != tc.want {
			t.Fatalf("CanManageMember(%q, %q) = %v, want %v", tc.actor, tc.target, got, tc.want)
		}
	}
}

func TestCanAssignRole(t *testing.T) {
	cases := []struct {
		actor, target, newRole string
		want                   bool
	}{
		{"owner", "member", "owner", true},
		{"owner", "admin", "member", true},
		{"owner", "owner", "admin", true},
		{"owner", "member", "guest", false},
		{"admin", "member", "member", true},
		{"admin", "member", "admin", false},
		{"admin", "member", "owner", false},
		{"admin", "admin", "member", false},
		{"admin", "owner", "member", false},
		{"member", "member", "member", false},
		{"member", "member", "admin", false},
	}
	for _, tc := range cases {
		if got := CanAssignRole(tc.actor, tc.target, tc.newRole); got != tc.want {
			t.Fatalf("CanAssignRole(%q, %q, %q) = %v, want %v", tc.actor, tc.target, tc.newRole, got, tc.want)
		}
	}
}

func TestCanInviteRole(t *testing.T) {
	cases := []struct {
		actor, invited string
		want           bool
	}{
		{"owner", "admin", true},
		{"owner", "member", true},
		{"owner", "owner", false},
		{"admin", "member", true},
		{"admin", "admin", false},
		{"admin", "owner", false},
		{"member", "member", false},
		{"member", "admin", false},
		{"owner", "guest", false},
	}
	for _, tc := range cases {
		if got := CanInviteRole(tc.actor, tc.invited); got != tc.want {
			t.Fatalf("CanInviteRole(%q, %q) = %v, want %v", tc.actor, tc.invited, got, tc.want)
		}
	}
}
