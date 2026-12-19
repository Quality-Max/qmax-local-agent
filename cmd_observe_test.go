package main

import "testing"

// target builds the nested shape the injected capture script emits.
func target(fields map[string]interface{}, attributes map[string]interface{}) rawStep {
	if attributes != nil {
		fields["attributes"] = attributes
	}
	return rawStep{"type": "click", "target": fields}
}

func TestStepLabel(t *testing.T) {
	cases := []struct {
		name string
		step rawStep
		want string
	}{
		{
			// The defect the first saucedemo walk exposed: form controls have no
			// textContent, so they all rendered as a bare "input".
			name: "form control uses accessible name and role",
			step: target(map[string]interface{}{
				"tag": "input", "role": "textbox", "accessibleName": "Username", "text": "",
			}, nil),
			want: `textbox "Username"`,
		},
		{
			name: "submit button named from its value attribute",
			step: target(map[string]interface{}{
				"tag": "input", "role": "button", "accessibleName": "Login", "text": "",
			}, nil),
			want: `button "Login"`,
		},
		{
			// A <form>'s textContent is every word it contains, which once
			// labelled a checkout submit as "Cancel".
			name: "form ignores textContent",
			step: target(map[string]interface{}{
				"tag": "form", "role": "", "accessibleName": "", "text": "CancelContinue",
			}, nil),
			want: "form",
		},
		{
			name: "text-bearing element without a role keeps its text",
			step: target(map[string]interface{}{
				"tag": "div", "role": "", "accessibleName": "", "text": "Swag Labs",
			}, nil),
			want: "Swag Labs",
		},
		{
			// Apps shipping neither label, aria-label nor placeholder.
			name: "falls back to data-test for display",
			step: target(map[string]interface{}{
				"tag": "a", "role": "", "accessibleName": "", "text": "",
			}, map[string]interface{}{"data-test": "shopping-cart-link"}),
			want: "shopping-cart-link",
		},
		{
			name: "falls back to name attribute when no data-test",
			step: target(map[string]interface{}{
				"tag": "input", "role": "textbox", "accessibleName": "", "text": "",
			}, map[string]interface{}{"name": "firstName"}),
			want: `textbox "firstName"`,
		},
		{
			name: "nothing identifying leaves the tag alone",
			step: target(map[string]interface{}{
				"tag": "div", "role": "", "accessibleName": "", "text": "",
			}, nil),
			want: "div",
		},
		{
			name: "long text is truncated",
			step: target(map[string]interface{}{
				"tag": "div", "role": "", "accessibleName": "",
				"text": "Accepted usernames are:standard_userlocked_out_userproblem_user",
			}, nil),
			want: "Accepted usernames are:standard_userlocked_out_u…",
		},
		{
			// Byte-slicing would leave a mangled rune at the cut.
			name: "truncation is rune-safe",
			step: target(map[string]interface{}{
				"tag": "div", "role": "", "accessibleName": "",
				"text": "Zahlungsinformationen für Bestellübersicht — Straße und Hausnummer",
			}, nil),
			want: "Zahlungsinformationen für Bestellübersicht — Str…",
		},
		{
			name: "step without a target does not panic",
			step: rawStep{"type": "navigate", "url": "https://example.com/"},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := stepLabel(tc.step)
			if got != tc.want {
				t.Errorf("stepLabel() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStepLabelReportsRedaction(t *testing.T) {
	step := target(map[string]interface{}{
		"tag": "input", "role": "textbox", "accessibleName": "Password",
		"text": "", "secret": true,
	}, nil)

	label, secret := stepLabel(step)
	if !secret {
		t.Error("a password field must report secret=true so its value is never printed")
	}
	if label != `textbox "Password"` {
		t.Errorf("label = %q, want %q", label, `textbox "Password"`)
	}
}
