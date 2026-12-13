package macro

import (
	"encoding/json"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Variables are the placeholders a macro's message may hold, as {{contact.first_name}} or,
// with a fallback for when the value is empty, {{contact.first_name|there}}.
// {{contact.attr.<key>}} reads a contact attribute. The bare contact names of campaigns
// ({{first_name}}, {{attr.<key>}}) work too.
var Variables = []string{
	"contact.first_name", "contact.last_name", "contact.full_name", "contact.email", "contact.phone", "contact.country",
	"agent.first_name", "agent.last_name", "agent.full_name", "agent.email",
	"conversation.reference_number", "conversation.subject",
	"inbox.name",
	"date", "time",
}

// AttributePrefix starts the variables of contact attributes.
const AttributePrefix = "contact.attr."

var variableRe = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.\-]+)\s*(?:\|([^{}]*))?\}\}`)

// Contact is what the contact variables read.
type Contact struct {
	FirstName, LastName, Email, Phone, Country string
	Attributes                                 json.RawMessage
}

// Agent is what the agent variables read.
type Agent struct {
	FirstName, LastName, Email string
}

// VarData is what the variables of one use of a macro read. Without a conversation (a new
// conversation not created yet) the contact and conversation variables are empty.
type VarData struct {
	Contact                  *Contact
	Agent                    Agent
	ReferenceNumber, Subject string
	InboxName                string
	Now                      time.Time
	// Lang picks the date and time format: month first for en-US, day first otherwise.
	Lang string
}

// Rendered is a macro's message with its variables filled in.
type Rendered struct {
	Content string `json:"content"`
	// Missing lists variables left empty, without a fallback.
	Missing []string `json:"missing"`
	// Unknown lists placeholders that are not variables; they are left as written.
	Unknown []string `json:"unknown"`
}

// Render fills the variables of an HTML message. Values are HTML-escaped; fallbacks are part
// of the HTML as written.
func Render(content string, d VarData) Rendered {
	missing, unknown := map[string]bool{}, map[string]bool{}
	var attrs map[string]any
	if d.Contact != nil && len(d.Contact.Attributes) > 0 {
		_ = json.Unmarshal(d.Contact.Attributes, &attrs)
	}
	out := variableRe.ReplaceAllStringFunc(content, func(match string) string {
		m := variableRe.FindStringSubmatch(match)
		name := canonicalVariable(m[1])
		if !KnownVariable(name) {
			unknown[m[1]] = true
			return match
		}
		val := strings.TrimSpace(variableValue(name, d, attrs))
		if val != "" {
			return html.EscapeString(val)
		}
		if fb := strings.TrimSpace(m[2]); fb != "" {
			return fb
		}
		missing[name] = true
		return ""
	})
	return Rendered{Content: out, Missing: sortedKeys(missing), Unknown: sortedKeys(unknown)}
}

// UsedVariables lists the variables a message uses, and the placeholders that are not variables.
func UsedVariables(content string) (known, unknown []string) {
	k, u := map[string]bool{}, map[string]bool{}
	for _, m := range variableRe.FindAllStringSubmatch(content, -1) {
		if name := canonicalVariable(m[1]); KnownVariable(name) {
			k[name] = true
		} else {
			u[m[1]] = true
		}
	}
	return sortedKeys(k), sortedKeys(u)
}

// KnownVariable reports whether name, in its canonical form, is a variable.
func KnownVariable(name string) bool {
	if key, ok := strings.CutPrefix(name, AttributePrefix); ok {
		return key != ""
	}
	for _, v := range Variables {
		if v == name {
			return true
		}
	}
	return false
}

// canonicalVariable maps the campaign names (first_name, attr.x) to their contact variables.
func canonicalVariable(name string) string {
	switch name {
	case "first_name", "last_name", "full_name", "email", "phone", "country":
		return "contact." + name
	}
	if key, ok := strings.CutPrefix(name, "attr."); ok {
		return AttributePrefix + key
	}
	return name
}

func variableValue(name string, d VarData, attrs map[string]any) string {
	if key, ok := strings.CutPrefix(name, AttributePrefix); ok {
		return attributeValue(attrs[key])
	}
	switch name {
	case "agent.first_name":
		return d.Agent.FirstName
	case "agent.last_name":
		return d.Agent.LastName
	case "agent.full_name":
		return strings.TrimSpace(d.Agent.FirstName + " " + d.Agent.LastName)
	case "agent.email":
		return d.Agent.Email
	case "conversation.reference_number":
		return d.ReferenceNumber
	case "conversation.subject":
		return d.Subject
	case "inbox.name":
		return d.InboxName
	case "date":
		if d.Now.IsZero() {
			return ""
		}
		if d.Lang == "en-US" {
			return d.Now.Format("01/02/2006")
		}
		return d.Now.Format("02/01/2006")
	case "time":
		if d.Now.IsZero() {
			return ""
		}
		if d.Lang == "en-US" {
			return d.Now.Format("3:04 PM")
		}
		return d.Now.Format("15:04")
	}
	c := d.Contact
	if c == nil {
		return ""
	}
	first := c.FirstName
	// Contacts created from a message without a name get their number as first name; a
	// greeting reads better with the fallback.
	if looksLikePhone(first) {
		first = ""
	}
	switch name {
	case "contact.first_name":
		return first
	case "contact.last_name":
		return c.LastName
	case "contact.full_name":
		return strings.TrimSpace(first + " " + c.LastName)
	case "contact.email":
		return c.Email
	case "contact.phone":
		return c.Phone
	case "contact.country":
		return c.Country
	}
	return ""
}

func attributeValue(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// looksLikePhone tells whether a name is only a phone number.
func looksLikePhone(s string) bool {
	digits := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' || r == ' ' || r == '-' || r == '(' || r == ')':
		default:
			return false
		}
	}
	return digits >= 6
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
