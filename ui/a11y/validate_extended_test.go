package a11y

import "testing"

func countCode(issues []Issue, code string) int {
	count := 0
	for _, issue := range issues {
		if issue.Code == code {
			count++
		}
	}
	return count
}

func issueWithCode(issues []Issue, code string) (Issue, bool) {
	for _, issue := range issues {
		if issue.Code == code {
			return issue, true
		}
	}
	return Issue{}, false
}

func TestValidateDuplicateIDs(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "dup", Role: RoleText, Label: "first"},
			{ID: "dup", Role: RoleText, Label: "second"},
		},
	}
	issues := Validate(root)
	if got := countCode(issues, CodeDuplicateID); got != 1 {
		t.Fatalf("duplicate issues = %d (%v), want 1", got, issues)
	}
	issue, _ := issueWithCode(issues, CodeDuplicateID)
	if issue.NodeID != "dup" || issue.Message == "" {
		t.Fatalf("duplicate issue = %+v", issue)
	}
}

func TestValidateHeadingLevels(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "low", Role: RoleHeading, Label: "Low", Level: 0},
			{ID: "high", Role: RoleHeading, Label: "High", Level: 7},
			{ID: "ok", Role: RoleHeading, Label: "OK", Level: 3},
			{ID: "text-level", Role: RoleText, Label: "Body", Level: 0},
		},
	}
	issues := Validate(root)
	if got := countCode(issues, CodeHeadingInvalidLevel); got != 2 {
		t.Fatalf("invalid level issues = %d (%v), want 2", got, issues)
	}
}

func TestValidateLiveRegionNames(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "empty", Role: RoleGroup, Live: LivePolite},
			{ID: "named", Role: RoleGroup, Live: LiveAssertive, Label: "Status"},
			{ID: "off", Role: RoleGroup, Live: LiveOff},
			{ID: "blank", Role: RoleGroup, Live: LivePolite, Label: "   "},
		},
	}
	issues := Validate(root)
	if got := countCode(issues, CodeLiveRegionEmptyName); got != 2 {
		t.Fatalf("live region issues = %d (%v), want 2", got, issues)
	}
	for _, issue := range issues {
		if issue.Code == CodeLiveRegionEmptyName && issue.NodeID == "named" {
			t.Fatalf("named live region reported: %+v", issue)
		}
	}
}

func TestValidateFocusSelfReference(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "next-self", Role: RoleButton, Label: "A", NextFocus: "next-self"},
			{ID: "prev-self", Role: RoleButton, Label: "B", PreviousFocus: "prev-self"},
			{ID: "fine", Role: RoleButton, Label: "C", NextFocus: "prev-self"},
		},
	}
	issues := Validate(root)
	if got := countCode(issues, CodeFocusSelfReference); got != 2 {
		t.Fatalf("self-reference issues = %d (%v), want 2", got, issues)
	}
	if got := countCode(issues, CodeFocusCycle); got != 0 {
		t.Fatalf("unexpected cycle issues: %v", issues)
	}
}

func TestValidateFocusCycle(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "a", Role: RoleButton, Label: "A", NextFocus: "b", PreviousFocus: "c"},
			{ID: "b", Role: RoleButton, Label: "B", NextFocus: "c", PreviousFocus: "a"},
			{ID: "c", Role: RoleButton, Label: "C", NextFocus: "a", PreviousFocus: "b"},
		},
	}
	issues := Validate(root)
	if got := countCode(issues, CodeFocusCycle); got != 1 {
		t.Fatalf("cycle issues = %d (%v), want 1 (next/previous duplicates deduped)", got, issues)
	}
	issue, _ := issueWithCode(issues, CodeFocusCycle)
	if issue.Message == "" {
		t.Fatalf("cycle issue has no message: %+v", issue)
	}
}

func TestValidateFocusTargetMissing(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "a", Role: RoleButton, Label: "A", NextFocus: "ghost"},
			{ID: "b", Role: RoleButton, Label: "B", PreviousFocus: "phantom"},
			{ID: "c", Role: RoleButton, Label: "C", NextFocus: "a"},
		},
	}
	issues := Validate(root)
	if got := countCode(issues, CodeFocusTargetMissing); got != 2 {
		t.Fatalf("missing target issues = %d (%v), want 2", got, issues)
	}
}

func TestValidateHandlesTreeCyclesAndSharedNodes(t *testing.T) {
	root := &Node{ID: "root", Role: RoleGroup}
	root.Children = []*Node{root}

	// Must terminate rather than recurse forever.
	issues := Validate(root)
	if got := countCode(issues, CodeNodeCycle); got != 1 {
		t.Fatalf("tree cycle issues = %d (%v), want 1", got, issues)
	}

	shared := &Node{ID: "shared", Role: RoleButton, Label: "Shared"}
	sharedRoot := &Node{ID: "shared-root", Role: RoleGroup, Children: []*Node{shared, shared}}
	if issues := Validate(sharedRoot); len(issues) != 0 {
		t.Fatalf("shared node produced issues: %v", issues)
	}

	nilChild := &Node{ID: "nil-child", Role: RoleGroup, Children: []*Node{nil}}
	if issues := Validate(nilChild); len(issues) != 0 {
		t.Fatalf("nil child produced issues: %v", issues)
	}
}

func TestExtractFocusLiveAndHiddenMetadata(t *testing.T) {
	node := makeNode("card", "Card", map[string]interface{}{
		"a11yLabel":     "Status",
		"hidden":        true,
		"tabIndex":      3,
		"focusOrder":    7,
		"aria-live":     "assertive",
		"nextFocus":     "next",
		"previousFocus": "previous",
	})
	got := Extract(node)
	if !got.Hidden {
		t.Fatal("hidden prop not extracted")
	}
	if !got.HasTabIndex || got.TabIndex != 3 {
		t.Fatalf("tabIndex = (%d, %v), want (3, true)", got.TabIndex, got.HasTabIndex)
	}
	if !got.HasFocusOrder || got.FocusOrder != 7 {
		t.Fatalf("focusOrder = (%d, %v), want (7, true)", got.FocusOrder, got.HasFocusOrder)
	}
	if got.Live != LiveAssertive {
		t.Fatalf("live = %q, want assertive", got.Live)
	}
	if got.NextFocus != "next" || got.PreviousFocus != "previous" {
		t.Fatalf("focus links = %q/%q", got.NextFocus, got.PreviousFocus)
	}

	cases := []struct {
		name string
		prop map[string]interface{}
		want LivePoliteness
	}{
		{"polite", map[string]interface{}{"aria-live": "polite"}, LivePolite},
		{"urgent", map[string]interface{}{"liveRegion": "urgent"}, LiveAssertive},
		{"off", map[string]interface{}{"live": "off"}, LiveOff},
		{"boolean true", map[string]interface{}{"live": true}, LivePolite},
		{"unknown", map[string]interface{}{"live": "chorus"}, LivePolite},
	}
	for _, tc := range cases {
		t.Run("live-"+tc.name, func(t *testing.T) {
			if got := Extract(makeNode("n", "Text", tc.prop)).Live; got != tc.want {
				t.Fatalf("live = %q, want %q", got, tc.want)
			}
		})
	}

	hiddenCases := []struct {
		name string
		prop map[string]interface{}
		want bool
	}{
		{"hidden", map[string]interface{}{"hidden": true}, true},
		{"aria-hidden", map[string]interface{}{"aria-hidden": "true"}, true},
		{"visible false", map[string]interface{}{"visible": false}, true},
		{"visible true", map[string]interface{}{"visible": true}, false},
		{"display none", map[string]interface{}{"display": "none"}, true},
		{"display block", map[string]interface{}{"display": "block"}, false},
		{"unset", nil, false},
	}
	for _, tc := range hiddenCases {
		t.Run("hidden-"+tc.name, func(t *testing.T) {
			if got := Extract(makeNode("n", "Text", tc.prop)).Hidden; got != tc.want {
				t.Fatalf("Hidden = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExtractAndValidateMalformedProps(t *testing.T) {
	root := makeNode("malformed", "Column", map[string]interface{}{
		"a11yLabel":  "Malformed",
		"hidden":     struct{ Value int }{Value: 1},
		"tabIndex":   []int{1, 2, 3},
		"focusOrder": map[string]string{"a": "b"},
		"aria-live":  3.5,
		"nextFocus":  42,
	}, makeNode("btn", "Button", map[string]interface{}{"text": "Go"}))

	tree := Extract(root)
	if tree == nil {
		t.Fatal("Extract returned nil")
	}
	issues := Validate(tree)
	if _, ok := issueWithCode(issues, CodeFocusTargetMissing); !ok {
		t.Fatalf("missing focus target not reported: %v", issues)
	}
}
