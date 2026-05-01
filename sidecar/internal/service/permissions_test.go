package service

import "testing"

func TestDecodeMemberPermissionsBackwardCompatibleDefaults(t *testing.T) {
	out := decodeMemberPermissions(`{"can_send_message":true,"allowed_tools":["codex"]}`)

	if !out.CanSendImages {
		t.Fatalf("expected can_send_images to default true")
	}
	if out.SandboxMode == "" || out.SandboxMode != "workspace-write" {
		t.Fatalf("unexpected sandbox default: %q", out.SandboxMode)
	}
	if out.ApprovalPolicy == "" || out.ApprovalPolicy != "on-request" {
		t.Fatalf("unexpected approval default: %q", out.ApprovalPolicy)
	}
}
