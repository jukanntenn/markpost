package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"markpost/internal/config"
	"markpost/internal/domain/delivery"
	domainpost "markpost/internal/domain/post"
	"markpost/internal/domain/user"
	"markpost/internal/infra"
)

// captureCard posts a card to a webhook that keeps what it received.
func captureCard(t *testing.T, params CardDeliveryParams) map[string]any {
	t.Helper()
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &received)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer server.Close()

	params.WebhookURL = server.URL
	if err := NewFeishuClient(5*time.Second).SendCard(context.Background(), params); err != nil {
		t.Fatalf("SendCard: %v", err)
	}
	return received
}

func emailCardParams() CardDeliveryParams {
	return CardDeliveryParams{
		PostURL:     "https://markpost.cc/p-abc",
		PostTitle:   "[RESOLVED] Pipeline run failed",
		BodyPreview: "The pipeline finished.",
		PostQID:     "p-abc",
		SiteURL:     "https://markpost.cc",
		Email: &EmailCardParams{
			FromName:    "Grafana",
			FromAddress: "grafana-alert@bytehome.fun",
			ToAddrs:     "grafana@mailrise.xyz",
			CcAddrs:     "ops@example.com",
			NotifyType:  domainpost.NotifyTypeFailure,
		},
	}
}

func plainText(content string) map[string]any {
	return map[string]any{"tag": "plain_text", "content": content}
}

func field(content string) map[string]any {
	return map[string]any{"is_short": true, "text": plainText(content)}
}

func signature(siteURL string) map[string]any {
	return map[string]any{"tag": "div", "text": map[string]any{
		"tag": "lark_md", "content": "Powered by [Markpost](" + siteURL + ")",
		"text_size": "notation", "text_color": "grey", "text_align": "center",
	}}
}

var emailCardButton = map[string]any{
	"tag": "button", "text": plainText("View full email"),
	"url": "https://markpost.cc/p-abc", "type": "primary", "width": "fill",
}

func TestFeishuClient_SendCard_Email(t *testing.T) {
	t.Run("takes the shape of an email notification", func(t *testing.T) {
		want := map[string]any{
			"msg_type": "interactive",
			"card": map[string]any{
				"schema": "2.0",
				"config": map[string]any{
					"update_multi": true,
					"summary":      map[string]any{"content": "Grafana: [RESOLVED] Pipeline run failed"},
				},
				"card_link": map[string]any{"url": "https://markpost.cc/p-abc"},
				"header": map[string]any{
					"title":    plainText("[RESOLVED] Pipeline run failed"),
					"subtitle": plainText("Grafana · grafana-alert@bytehome.fun"),
					"template": "red",
					"icon":     map[string]any{"tag": "standard_icon", "token": emailCardIconToken, "color": "red"},
					"text_tag_list": []any{
						map[string]any{"tag": "text_tag", "text": plainText("FAILURE"), "color": "red"},
					},
				},
				"body": map[string]any{"elements": []any{
					map[string]any{"tag": "div", "text": map[string]any{
						"tag": "plain_text", "content": "The pipeline finished.", "lines": float64(emailCardPreviewLines),
					}},
					map[string]any{"tag": "div", "fields": []any{
						field("TO    grafana@mailrise.xyz"),
						field("CC    ops@example.com"),
					}},
					emailCardButton,
					map[string]any{"tag": "hr"},
					signature("https://markpost.cc"),
				}},
			},
		}
		if got := captureCard(t, emailCardParams()); !reflect.DeepEqual(got, want) {
			t.Errorf("card =\n%s\nwant\n%s", asJSON(t, got), asJSON(t, want))
		}
	})

	t.Run("names a sender without a display name by its address", func(t *testing.T) {
		params := emailCardParams()
		params.Email.FromName = ""
		card := captureCard(t, params)
		if got := subtitleOf(t, cardHeader(t, card)); got != "grafana-alert@bytehome.fun" {
			t.Errorf("subtitle = %q, want the address", got)
		}
		if got := summaryOf(t, card); got != "grafana-alert@bytehome.fun: [RESOLVED] Pipeline run failed" {
			t.Errorf("summary = %q, want the address leading", got)
		}
	})

	for name, tc := range map[string]struct {
		notifyType domainpost.NotifyType
		template   string
		label      string
	}{
		"info":    {domainpost.NotifyTypeInfo, "blue", "INFO"},
		"success": {domainpost.NotifyTypeSuccess, "green", "SUCCESS"},
		"warning": {domainpost.NotifyTypeWarning, "orange", "WARNING"},
		"failure": {domainpost.NotifyTypeFailure, "red", "FAILURE"},
	} {
		t.Run("colours the header "+name, func(t *testing.T) {
			params := emailCardParams()
			params.Email.NotifyType = tc.notifyType
			header := cardHeader(t, captureCard(t, params))
			if want := map[string]any{"tag": "standard_icon", "token": emailCardIconToken, "color": tc.template}; header["template"] != tc.template || !reflect.DeepEqual(header["icon"], want) {
				t.Errorf("template, icon = %v, %v, want %v, %v", header["template"], header["icon"], tc.template, want)
			}
			// The colour alone does not say which type it is: the tag does.
			wantTag := []any{map[string]any{"tag": "text_tag", "text": plainText(tc.label), "color": tc.template}}
			if tags := header["text_tag_list"]; !reflect.DeepEqual(tags, wantTag) {
				t.Errorf("text_tag_list = %v, want %v", tags, wantTag)
			}
		})
	}

	t.Run("leaves out the excerpt and the recipients when the message has neither", func(t *testing.T) {
		params := emailCardParams()
		params.CardLinkURL = "https://markpost.cc/custom/{{.QID}}"
		params.BodyPreview = "  "
		params.Email.ToAddrs, params.Email.CcAddrs = "", ""
		want := []any{emailCardButton, map[string]any{"tag": "hr"}, signature("https://markpost.cc")}
		if elements := cardElements(t, captureCard(t, params)); !reflect.DeepEqual(elements, want) {
			t.Errorf("elements =\n%s\nwant\n%s", asJSON(t, elements), asJSON(t, want))
		}
	})

	t.Run("shows the way into the message on a card that is itself the link", func(t *testing.T) {
		card := captureCard(t, emailCardParams())
		if link := mustAs[map[string]any](t, cardOf(t, card)["card_link"], "card.card_link"); link["url"] != "https://markpost.cc/p-abc" {
			t.Errorf("card_link = %v, want the post", link)
		}
		var buttons []map[string]any
		for i, element := range cardElements(t, card) {
			if e := mustAs[map[string]any](t, element, fmt.Sprintf("card.body.elements[%d]", i)); e["tag"] == "button" {
				buttons = append(buttons, e)
			}
		}
		if want := []map[string]any{emailCardButton}; !reflect.DeepEqual(buttons, want) {
			t.Errorf("buttons = %s, want %s", asJSON(t, buttons), asJSON(t, want))
		}
	})

	t.Run("signs with the site it was sent from", func(t *testing.T) {
		params := emailCardParams()
		params.SiteURL = config.ProjectURL
		elements := cardElements(t, captureCard(t, params))
		if last := elements[len(elements)-1]; !reflect.DeepEqual(last, signature(config.ProjectURL)) {
			t.Errorf("last element = %v, want the signature linking %s", last, config.ProjectURL)
		}
	})

	t.Run("cuts the summary short", func(t *testing.T) {
		params := emailCardParams()
		params.Email.FromName = strings.Repeat("名", emailCardSummaryMaxRunes)
		params.PostTitle = "Alert"
		if got := []rune(summaryOf(t, captureCard(t, params))); len(got) != emailCardSummaryMaxRunes {
			t.Errorf("summary is %d runes, want at most %d", len(got), emailCardSummaryMaxRunes)
		}
	})

	t.Run("a markdown post's card is what it was", func(t *testing.T) {
		card := captureCard(t, CardDeliveryParams{
			PostURL: "https://markpost.cc/p-abc", PostTitle: "Notes", BodyPreview: "Some **markdown**.", PostQID: "p-abc",
		})
		want := map[string]any{
			"msg_type": "interactive",
			"card": map[string]any{
				"schema":    "2.0",
				"config":    map[string]any{"update_multi": true},
				"card_link": map[string]any{"url": "https://markpost.cc/p-abc"},
				"header":    map[string]any{"title": plainText("Notes")},
				"body": map[string]any{"elements": []any{
					map[string]any{"tag": "markdown", "content": "Some **markdown**."},
				}},
			},
		}
		if !reflect.DeepEqual(card, want) {
			t.Errorf("card =\n%s\nwant\n%s", asJSON(t, card), asJSON(t, want))
		}
	})
}

func cardOf(t *testing.T, message map[string]any) map[string]any {
	return mustAs[map[string]any](t, message["card"], "card")
}

func cardHeader(t *testing.T, message map[string]any) map[string]any {
	return mustAs[map[string]any](t, cardOf(t, message)["header"], "card.header")
}

func subtitleOf(t *testing.T, header map[string]any) string {
	subtitle := mustAs[map[string]any](t, header["subtitle"], "card.header.subtitle")
	return mustAs[string](t, subtitle["content"], "card.header.subtitle.content")
}

func summaryOf(t *testing.T, message map[string]any) string {
	config := mustAs[map[string]any](t, cardOf(t, message)["config"], "card.config")
	summary := mustAs[map[string]any](t, config["summary"], "card.config.summary")
	return mustAs[string](t, summary["content"], "card.config.summary.content")
}

func cardElements(t *testing.T, message map[string]any) []any {
	body := mustAs[map[string]any](t, cardOf(t, message)["body"], "card.body")
	return mustAs[[]any](t, body["elements"], "card.body.elements")
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func TestPostDeliveryService_Send_Email(t *testing.T) {
	loadDeliveryTestConfig(t)
	ctx := context.Background()
	db := infra.SetupTestDB(t)
	emails := infra.NewPostEmailRepository(db)

	u := &user.User{Email: "alice@example.com", Username: "alice", Password: "x", PostKey: "pk-email"}
	if err := db.Create(u).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	emailPost := &domainpost.Post{Title: "Alert", Body: "excerpt", Kind: domainpost.KindEmail, UserID: u.ID}
	if err := emails.CreateEmail(ctx, emailPost, &domainpost.Email{
		UserID: u.ID, RawMIME: []byte("From: a@example.com\r\n\r\nbody\r\n"),
		FromName: "Grafana", FromAddress: "g@example.com", ToAddrs: "ops@example.com", CcAddrs: "ops-cc@example.com",
		NotifyType: domainpost.NotifyTypeWarning,
	}); err != nil {
		t.Fatalf("seed email post: %v", err)
	}
	markdownPost := &domainpost.Post{QID: "p-notes", Title: "Notes", Body: "body", UserID: u.ID}
	if err := db.Create(markdownPost).Error; err != nil {
		t.Fatalf("seed markdown post: %v", err)
	}
	channel := func(webhook string) *delivery.Channel {
		return &delivery.Channel{
			UserID: u.ID, Kind: delivery.ChannelKindFeishu, Enabled: true,
			Configuration: makeFeishuChannelConfig(webhook),
		}
	}

	t.Run("an email post is delivered as an email card", func(t *testing.T) {
		var card map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var received map[string]any
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &received)
			card, _ = received["card"].(map[string]any)
			_, _ = w.Write([]byte(`{"code":0}`))
		}))
		defer server.Close()

		svc := NewPostDeliveryService().WithEmailReader(emails)
		if err := svc.Send(ctx, emailPost, channel(server.URL)); err != nil {
			t.Fatalf("Send: %v", err)
		}
		header := cardHeader(t, map[string]any{"card": card})
		if want := map[string]any{"tag": "standard_icon", "token": emailCardIconToken, "color": "orange"}; header["template"] != "orange" || subtitleOf(t, header) != "Grafana · g@example.com" || !reflect.DeepEqual(header["icon"], want) {
			t.Errorf("header = %v, want the sender as subtitle, the warning colour and its icon", header)
		}
		elements := cardElements(t, map[string]any{"card": card})
		wantFields := []any{field("TO    ops@example.com"), field("CC    ops-cc@example.com")}
		if fields := mustAs[map[string]any](t, elements[1], "card.body.elements[1]")["fields"]; !reflect.DeepEqual(fields, wantFields) {
			t.Errorf("fields = %v, want %v", fields, wantFields)
		}
		// The deployment names no public address, so the signature links to
		// the project.
		if last := elements[len(elements)-1]; !reflect.DeepEqual(last, signature(config.ProjectURL)) {
			t.Errorf("last element = %v, want the signature linking %s", last, config.ProjectURL)
		}
	})

	t.Run("fails without an email reader", func(t *testing.T) {
		called := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			_, _ = w.Write([]byte(`{"code":0}`))
		}))
		defer server.Close()

		err := NewPostDeliveryService().Send(ctx, emailPost, channel(server.URL))
		if err == nil || !strings.Contains(err.Error(), "no email reader") {
			t.Errorf("err = %v, want the missing reader named", err)
		}
		if called {
			t.Error("the webhook was called for a card that could not be built")
		}
	})

	t.Run("fails when the post has no email half", func(t *testing.T) {
		orphan := &domainpost.Post{ID: markdownPost.ID, QID: markdownPost.QID, Title: "Notes", Kind: domainpost.KindEmail, UserID: u.ID}
		if err := NewPostDeliveryService().WithEmailReader(emails).Send(ctx, orphan, channel("https://example.com/unused")); err == nil {
			t.Error("expected an error for an email post without its message")
		}
	})

	t.Run("a markdown post needs no email reader", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"code":0}`))
		}))
		defer server.Close()

		if err := NewPostDeliveryService().Send(ctx, markdownPost, channel(server.URL)); err != nil {
			t.Errorf("Send: %v", err)
		}
	})
}
