package harness

import "testing"

func TestChoosePermissionOptionClaudeDialog(t *testing.T) {
	options := []AvenorOption{
		{OptionID: "1", Kind: "allow", Label: "Yes"},
		{OptionID: "2", Kind: "allow", Label: "Yes, and don't ask again for rm commands in /work"},
		{OptionID: "3", Kind: "reject", Label: "No, and tell Claude what to do differently (esc)"},
	}
	optionID, decision, answeredBy, ok := choosePermissionOption(options, "allow", "")
	if !ok || optionID != "1" || decision != "allow" || answeredBy != "client" {
		t.Fatalf("allow = (%q, %q, %q, %v), want (1, allow, client, true)", optionID, decision, answeredBy, ok)
	}
	optionID, decision, answeredBy, ok = choosePermissionOption(options, "deny", "")
	if !ok || optionID != "3" || decision != "deny" || answeredBy != "client" {
		t.Fatalf("deny = (%q, %q, %q, %v), want (3, deny, client, true)", optionID, decision, answeredBy, ok)
	}
}

func TestChoosePermissionOptionCodexDialog(t *testing.T) {
	options := []AvenorOption{
		{OptionID: "reject", Kind: "reject"},
		{OptionID: "allow", Kind: "allow"},
	}
	optionID, decision, answeredBy, ok := choosePermissionOption(options, "allow", "")
	if !ok || optionID != "allow" || decision != "allow" || answeredBy != "client" {
		t.Fatalf("allow = (%q, %q, %q, %v), want (allow, allow, client, true)", optionID, decision, answeredBy, ok)
	}
	optionID, decision, answeredBy, ok = choosePermissionOption(options, "deny", "")
	if !ok || optionID != "reject" || decision != "deny" || answeredBy != "client" {
		t.Fatalf("deny = (%q, %q, %q, %v), want (reject, deny, client, true)", optionID, decision, answeredBy, ok)
	}
}

func TestChoosePermissionOptionPersistentOnlyAllowFailsClosed(t *testing.T) {
	options := []AvenorOption{
		{OptionID: "allow_always", Kind: "allow", Label: "Always allow"},
		{OptionID: "allow_all", Kind: "allow", Label: "Allow all commands for this session"},
		{OptionID: "reject_once", Kind: "reject", Label: "No"},
	}
	optionID, decision, answeredBy, ok := choosePermissionOption(options, "allow", "")
	if !ok || optionID != "reject_once" || decision != "deny" || answeredBy != "derby" {
		t.Fatalf("persistent allow = (%q, %q, %q, %v), want derby deny via reject_once", optionID, decision, answeredBy, ok)
	}
	optionID, decision, answeredBy, ok = choosePermissionOption(options[:2], "allow", "")
	if ok || optionID != "" || decision != "" || answeredBy != "" {
		t.Fatalf("persistent-only allow = (%q, %q, %q, %v), want no selection", optionID, decision, answeredBy, ok)
	}
}
