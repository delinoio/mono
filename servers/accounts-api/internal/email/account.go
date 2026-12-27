// SPDX-License-Identifier: FSL-1.1-ALv2

package email

import (
	"html/template"
	"strings"
	"time"

	ttemplate "text/template"
)

const (
	// KindAccountDataExport is a personal account data export email.
	KindAccountDataExport Kind = "account_data_export"
)

// AccountDataExport describes an account data export email.
type AccountDataExport struct {
	ExportID   string
	To         string
	CreateTime time.Time
	Payload    string
}

type accountDataExportData struct {
	Created string
	Payload string
}

var accountDataExportText = ttemplate.Must(ttemplate.New("text").Parse(`Your Delino account data export is ready.

Generated on {{.Created}}.

Account data (JSON):
{{.Payload}}

If you did not request this export, review your active sessions and security settings in Delino Accounts.
`))

var accountDataExportHTML = template.Must(template.New("html").Parse(`<!doctype html>
<html lang="en">
<body style="font-family: sans-serif; line-height: 1.5;">
<p>Your Delino account data export is ready.</p>
<p>Generated on {{.Created}}.</p>
<pre style="background: #f2f4f6; padding: 16px; border-radius: 12px; overflow-x: auto;">{{.Payload}}</pre>
<p>If you did not request this export, review your active sessions and security settings in Delino Accounts.</p>
</body>
</html>
`))

// AccountDataExportMessage renders the account data export email.
func AccountDataExportMessage(exp AccountDataExport) (Message, error) {
	data := accountDataExportData{
		Created: exp.CreateTime.UTC().Format("January 2, 2006 15:04 UTC"),
		Payload: exp.Payload,
	}
	var text, html strings.Builder
	if err := accountDataExportText.Execute(&text, data); err != nil {
		return Message{}, err
	}
	if err := accountDataExportHTML.Execute(&html, data); err != nil {
		return Message{}, err
	}
	return Message{
		Kind:           KindAccountDataExport,
		To:             exp.To,
		Subject:        "Your Delino account data export",
		Text:           text.String(),
		HTML:           html.String(),
		IdempotencyKey: "account-data-export/" + exp.ExportID,
	}, nil
}
