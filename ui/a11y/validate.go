package a11y

import (
	"fmt"
	"sort"
	"strings"
)

// Issue codes reported by Validate.
const (
	CodeButtonMissingName   = "button-missing-name"
	CodeImageMissingAlt     = "image-missing-alt"
	CodeInputMissingLabel   = "input-missing-label"
	CodeHeadingMissingText  = "heading-missing-text"
	CodeLinkMissingName     = "link-missing-name"
	CodeCheckboxMissingName = "checkbox-missing-name"
	CodeSwitchMissingName   = "switch-missing-name"
	CodeSliderMissingName   = "slider-missing-name"
	CodeTabMissingName      = "tab-missing-name"

	CodeDuplicateID         = "duplicate-id"
	CodeHeadingInvalidLevel = "heading-invalid-level"
	CodeLiveRegionEmptyName = "live-region-empty-name"
	CodeFocusSelfReference  = "focus-self-reference"
	CodeFocusCycle          = "focus-cycle"
	CodeFocusTargetMissing  = "focus-target-missing"
	CodeNodeCycle           = "node-cycle"
)

// Issue describes one accessibility validation finding.
type Issue struct {
	NodeID  string
	Role    Role
	Code    string
	Message string
}

// String renders an issue for logs and tests.
func (i Issue) String() string {
	if i.NodeID != "" {
		return fmt.Sprintf("%s: %s: %s", i.NodeID, i.Code, i.Message)
	}
	return fmt.Sprintf("%s: %s", i.Code, i.Message)
}

// Validate checks a semantic tree for common accessibility defects.
//
// It reports missing accessible names on buttons, links, tabs, checkboxes,
// switches, and sliders; missing alt text on images; missing labels on text
// inputs; empty headings; invalid heading levels; duplicate node IDs; live
// regions without an accessible name; and broken explicit focus links
// (self-references, missing targets, and cycles). Malformed trees, including
// nil roots, nil children, shared nodes, and cycles, are reported or skipped
// without panicking.
func Validate(root *Node) []Issue {
	var issues []Issue
	state := validationState{
		seenIDs: make(map[string]*Node),
		visited: make(map[*Node]bool),
		path:    make(map[*Node]bool),
	}
	state.walk(root, &issues)
	validateFocusLinks(state.order, &issues)
	return issues
}

type validationState struct {
	seenIDs map[string]*Node
	visited map[*Node]bool
	path    map[*Node]bool
	order   []*Node
}

func (s *validationState) walk(node *Node, issues *[]Issue) {
	if node == nil {
		return
	}
	if s.path[node] {
		*issues = append(*issues, Issue{
			NodeID:  node.ID,
			Role:    node.Role,
			Code:    CodeNodeCycle,
			Message: "accessibility tree contains a cycle",
		})
		return
	}
	if s.visited[node] {
		return
	}
	s.visited[node] = true
	s.path[node] = true
	defer delete(s.path, node)
	s.order = append(s.order, node)

	report := func(code, message string) {
		*issues = append(*issues, Issue{
			NodeID:  node.ID,
			Role:    node.Role,
			Code:    code,
			Message: message,
		})
	}

	if node.ID != "" {
		if first, exists := s.seenIDs[node.ID]; exists && first != node {
			report(CodeDuplicateID, "duplicate node ID "+node.ID)
		} else {
			s.seenIDs[node.ID] = node
		}
	}

	switch node.Role {
	case RoleButton:
		if node.Label == "" {
			report(CodeButtonMissingName, "button has no accessible name or label")
		}
	case RoleImage:
		if node.Label == "" {
			report(CodeImageMissingAlt, "image has no alt text or accessible label")
		}
	case RoleTextInput:
		if node.Label == "" {
			report(CodeInputMissingLabel, "text input has no accessible label")
		}
	case RoleHeading:
		if node.Label == "" {
			report(CodeHeadingMissingText, "heading has no text content")
		}
	case RoleLink:
		if node.Label == "" {
			report(CodeLinkMissingName, "link has no accessible name")
		}
	case RoleCheckbox:
		if node.Label == "" {
			report(CodeCheckboxMissingName, "checkbox has no accessible name")
		}
	case RoleSwitch:
		if node.Label == "" {
			report(CodeSwitchMissingName, "switch has no accessible name")
		}
	case RoleSlider:
		if node.Label == "" {
			report(CodeSliderMissingName, "slider has no accessible name")
		}
	case RoleTab:
		if node.Label == "" {
			report(CodeTabMissingName, "tab has no accessible name")
		}
	}

	if node.Role == RoleHeading && (node.Level < 1 || node.Level > 6) {
		report(CodeHeadingInvalidLevel, fmt.Sprintf("heading level %d is outside 1..6", node.Level))
	}
	if node.Live != "" && node.Live != LiveOff && strings.TrimSpace(node.Label) == "" {
		report(CodeLiveRegionEmptyName, "live region has no accessible name")
	}

	for _, child := range node.Children {
		s.walk(child, issues)
	}
}

func validateFocusLinks(order []*Node, issues *[]Issue) {
	byID := make(map[string]*Node)
	for _, node := range order {
		if node.ID == "" {
			continue
		}
		if _, exists := byID[node.ID]; !exists {
			byID[node.ID] = node
		}
	}

	report := func(node *Node, code, message string) {
		role := Role("")
		if node != nil {
			role = node.Role
		}
		nodeID := ""
		if node != nil {
			nodeID = node.ID
		}
		*issues = append(*issues, Issue{
			NodeID:  nodeID,
			Role:    role,
			Code:    code,
			Message: message,
		})
	}

	reportedSelf := make(map[string]bool)
	for _, node := range order {
		if node == nil || node.ID == "" {
			continue
		}
		for _, link := range []struct {
			name   string
			target string
		}{
			{"next", node.NextFocus},
			{"previous", node.PreviousFocus},
		} {
			if link.target == "" {
				continue
			}
			if link.target == node.ID {
				key := node.ID + "\x00" + link.name
				if !reportedSelf[key] {
					reportedSelf[key] = true
					report(node, CodeFocusSelfReference, fmt.Sprintf("%s focus link points at the node itself", link.name))
				}
				continue
			}
			if _, exists := byID[link.target]; !exists {
				report(node, CodeFocusTargetMissing, fmt.Sprintf("%s focus link targets missing node %q", link.name, link.target))
			}
		}
	}

	reportedCycles := make(map[string]bool)
	detectFocusCycles(order, byID, func(node *Node) string { return node.NextFocus }, issues, reportedCycles)
	detectFocusCycles(order, byID, func(node *Node) string { return node.PreviousFocus }, issues, reportedCycles)
}

// detectFocusCycles finds cycles in one explicit focus-link graph. Cycles are
// reported once per canonical member set, so a next/previous pair describing
// the same loop does not produce duplicate issues.
func detectFocusCycles(order []*Node, byID map[string]*Node, link func(*Node) string, issues *[]Issue, reported map[string]bool) {
	state := make(map[string]int) // 0 unvisited, 1 on stack, 2 done
	var stack []string

	var visit func(id string)
	visit = func(id string) {
		state[id] = 1
		stack = append(stack, id)

		next := ""
		if node := byID[id]; node != nil {
			next = link(node)
		}
		if next != "" && next != id {
			if _, exists := byID[next]; exists {
				switch state[next] {
				case 1:
					start := -1
					for index, member := range stack {
						if member == next {
							start = index
							break
						}
					}
					if start >= 0 {
						cycle := append([]string(nil), stack[start:]...)
						key := canonicalCycleKey(cycle)
						if !reported[key] {
							reported[key] = true
							path := append(append([]string(nil), cycle...), next)
							*issues = append(*issues, Issue{
								NodeID:  next,
								Role:    byID[next].Role,
								Code:    CodeFocusCycle,
								Message: "focus links form a cycle: " + strings.Join(path, " -> "),
							})
						}
					}
				case 0:
					visit(next)
				}
			}
		}

		stack = stack[:len(stack)-1]
		state[id] = 2
	}

	for _, node := range order {
		if node == nil || node.ID == "" {
			continue
		}
		if state[node.ID] == 0 {
			visit(node.ID)
		}
	}
}

func canonicalCycleKey(cycle []string) string {
	members := append([]string(nil), cycle...)
	sort.Strings(members)
	return strings.Join(members, "\x00")
}
