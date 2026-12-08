package a11y

import "fmt"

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
// It currently checks for missing accessible names on buttons, links, tabs,
// checkboxes, switches, and sliders; missing alt text on images; missing labels
// on text inputs; and empty headings. More rules can be added without changing
// the result shape.
func Validate(root *Node) []Issue {
	var issues []Issue
	validateNode(root, &issues)
	return issues
}

func validateNode(node *Node, issues *[]Issue) {
	if node == nil {
		return
	}
	missing := func(code, message string) {
		*issues = append(*issues, Issue{
			NodeID:  node.ID,
			Role:    node.Role,
			Code:    code,
			Message: message,
		})
	}

	switch node.Role {
	case RoleButton:
		if node.Label == "" {
			missing(CodeButtonMissingName, "button has no accessible name or label")
		}
	case RoleImage:
		if node.Label == "" {
			missing(CodeImageMissingAlt, "image has no alt text or accessible label")
		}
	case RoleTextInput:
		if node.Label == "" {
			missing(CodeInputMissingLabel, "text input has no accessible label")
		}
	case RoleHeading:
		if node.Label == "" {
			missing(CodeHeadingMissingText, "heading has no text content")
		}
	case RoleLink:
		if node.Label == "" {
			missing(CodeLinkMissingName, "link has no accessible name")
		}
	case RoleCheckbox:
		if node.Label == "" {
			missing(CodeCheckboxMissingName, "checkbox has no accessible name")
		}
	case RoleSwitch:
		if node.Label == "" {
			missing(CodeSwitchMissingName, "switch has no accessible name")
		}
	case RoleSlider:
		if node.Label == "" {
			missing(CodeSliderMissingName, "slider has no accessible name")
		}
	case RoleTab:
		if node.Label == "" {
			missing(CodeTabMissingName, "tab has no accessible name")
		}
	}

	for _, child := range node.Children {
		validateNode(child, issues)
	}
}
