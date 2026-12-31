package billing_test

import (
	"testing"

	"clara/internal/apperror"
	"clara/internal/selected/billing/cloud"
)

func TestPlanSettings(t *testing.T) {
	input := billing.Settings{DefaultTierID: "small",
		Plans: []billing.Plan{
			{ID: "pro", Name: " Pro ", Term: "monthly", Published: true, Notes: []billing.Note{{Text: " Terms "}}},
			{ID: "pass", Name: "Pass", Term: "unlimited", Published: true, Archived: true},
		},
		Tiers: []billing.Tier{
			{ID: "life", PlanID: "pass", Price: "100", Unlimited: true},
			{ID: "small", PlanID: "pro", Label: " Small ", BalanceOnly: true, Benefits: []billing.Benefit{{Icon: "custom", Text: " Example "}}},
			{ID: "large", PlanID: "pro", Label: "Large", Unlimited: true, Price: "50.00"},
		},
	}
	catalog := input.Clone()
	if err := catalog.Normalize(); err != nil {
		t.Fatal(err)
	}
	small, large, life := catalog.Tiers[0], catalog.Tiers[1], catalog.Tiers[2]
	if small.Name != "Pro Small" || !small.Monthly || small.NoExpiration || small.DefaultDuration != 0 ||
		len(small.Offers) != 0 || small.Benefits[0].Text != "Example" || catalog.Plans[0].Notes[0].Text != "Terms" ||
		large.Price != "50" || len(large.Offers) != 1 || !large.Offers[0].Monthly || large.Offers[0].ID != "large" ||
		!life.NoExpiration || !life.Archived || life.Published || !life.Offers[0].NoExpiration {
		t.Fatalf("normalized catalog: %+v", catalog)
	}
	if input.Plans[0].Notes[0].Text != " Terms " || input.Tiers[1].Benefits[0].Text != " Example " {
		t.Fatal("normalization mutated the source of a clone")
	}
	for _, test := range []struct {
		name, reason string
		edit         func(*billing.Settings)
	}{
		{"unsupported term", "billing_plan_invalid", func(s *billing.Settings) { s.Plans[0].Term = "720h" }},
		{"duplicate plan", "billing_plan_invalid", func(s *billing.Settings) { s.Plans[1].ID = "pro" }},
		{"empty plan", "billing_plan_invalid", func(s *billing.Settings) { s.Tiers = s.Tiers[1:] }},
		{"missing plan", "billing_plan_invalid", func(s *billing.Settings) { s.Tiers[2].PlanID = "unknown" }},
		{"duplicate tier", "billing_tier_invalid", func(s *billing.Settings) { s.Tiers[2].ID = "life" }},
		{"missing label", "billing_tier_label_invalid", func(s *billing.Settings) { s.Tiers[2].Label = "" }},
		{"duplicate label", "billing_tier_label_invalid", func(s *billing.Settings) { s.Tiers[2].Label = "Small" }},
		{"missing icon", "billing_benefit_invalid", func(s *billing.Settings) { s.Tiers[1].Benefits[0].Icon = "" }},
		{"empty note", "billing_note_invalid", func(s *billing.Settings) { s.Plans[0].Notes[0] = billing.Note{} }},
		{"missing URL", "billing_note_invalid", func(s *billing.Settings) { s.Plans[0].Notes[0].LinkText = "More" }},
		{"invalid URL", "billing_note_invalid", func(s *billing.Settings) {
			s.Plans[0].Notes[0] = billing.Note{LinkText: "More", URL: "ftp://example.org"}
		}},
		{"invalid price", "billing_offer_invalid", func(s *billing.Settings) { s.Tiers[0].Price = "0" }},
		{"archived default", "billing_default_tier_not_found", func(s *billing.Settings) { s.DefaultTierID = "life" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog := input.Clone()
			test.edit(&catalog)
			if detail, _ := apperror.Details(catalog.Normalize()); detail.Reason != test.reason {
				t.Fatalf("reason = %q, want %q", detail.Reason, test.reason)
			}
		})
	}
}
