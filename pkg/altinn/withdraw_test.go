package altinn_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Client.WithdrawMaskinportenSchema", func() {
	var (
		fake          *fakeAltinn
		tokenProvider *fakeTokenProvider
		client        *altinn.Client
	)

	BeforeEach(func() {
		fake = newFakeAltinn(strings.Replace(exampleAPI, `"status": "Completed",`, `"status": "Completed",
  "delegable": true,
  "visible": true,
  "isOneTimeConsent": false,
  "versionId": 7,
  "createdAt": "2026-11-01T10:00:00+00:00",
  "updatedAt": "2026-11-02T10:00:00+00:00",`, 1))
		tokenProvider = &fakeTokenProvider{}
		client = altinn.NewClient(fake.server.URL, fake.server.Client(), "123456789", "acme", tokenProvider)
	})

	It("puts the resource back withdrawn, with the rest as Altinn gave it", func() {
		wrote, err := client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

		Expect(err).NotTo(HaveOccurred())
		Expect(wrote).To(BeTrue())
		Expect(fake.writes).To(HaveLen(1))
		Expect(fake.writes[0].method).To(Equal(http.MethodPut))
		Expect(fake.writes[0].path).To(Equal("/resourceregistry/api/v1/resource/acme-example-api"))
		Expect(fake.writes[0].authorization).To(Equal("Bearer test-token"))
		Expect(fake.writes[0].contentType).To(Equal("application/json"))
		Expect(fake.writes[0].body).To(MatchJSON(`{
			"identifier": "acme-example-api",
			"title": {"en": "Example API", "nb": "Eksempel-API", "nn": "Eksempel-API"},
			"description": {"en": "The example", "nb": "Eksempelet", "nn": "Eksempelet"},
			"rightDescription": {"en": "Allows", "nb": "Gir", "nn": "Gir"},
			"homepage": "https://example.com/api",
			"contactPoints": [{"category": "Kundesenter", "email": "post@example.com", "telephone": "", "contactPage": ""}],
			"keywords": [{"word": "eksempel", "language": "nb"}],
			"status": "Withdrawn",
			"delegable": false,
			"visible": false,
			"isOneTimeConsent": false,
			"versionId": 7,
			"createdAt": "2026-11-01T10:00:00+00:00",
			"updatedAt": "2026-11-02T10:00:00+00:00",
			"resourceReferences": [
				{"referenceSource": "Default", "reference": "acme:example:read", "referenceType": "MaskinportenScope"},
				{"referenceSource": "Default", "reference": "https://example.com", "referenceType": "Uri"}
			],
			"resourceType": "MaskinportenSchema",
			"hasCompetentAuthority": {"organization": "123456789", "orgcode": "acme"}
		}`))
	})

	It("fails with ErrNotFound without writing when Altinn has no resource with the id", func() {
		fake.resourceStatus = http.StatusNotFound

		_, err := client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

		Expect(err).To(MatchError(altinn.ErrNotFound))
		Expect(fake.writes).To(BeEmpty())
	})

	It("does nothing when the resource is already withdrawn", func() {
		fake.resourceBody = strings.NewReplacer(
			`"status": "Completed"`, `"status": "Withdrawn"`,
			`"delegable": true`, `"delegable": false`,
			`"visible": true`, `"visible": false`,
		).Replace(fake.resourceBody)

		wrote, err := client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

		Expect(err).NotTo(HaveOccurred())
		Expect(wrote).To(BeFalse())
		Expect(fake.writes).To(BeEmpty())
	})

	DescribeTable("sends the contact points Altinn has, and an empty list when it has none",
		func(inAltinn, sent string) {
			var resource map[string]json.RawMessage
			Expect(json.Unmarshal([]byte(fake.resourceBody), &resource)).To(Succeed())
			delete(resource, "contactPoints")
			if inAltinn != "" {
				resource["contactPoints"] = json.RawMessage(inAltinn)
			}
			body, err := json.Marshal(resource)
			Expect(err).NotTo(HaveOccurred())
			fake.resourceBody = string(body)

			_, err = client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

			Expect(err).NotTo(HaveOccurred())
			Expect(fake.writes).To(HaveLen(1))
			var written map[string]json.RawMessage
			Expect(json.Unmarshal([]byte(fake.writes[0].body), &written)).To(Succeed())
			Expect(string(written["contactPoints"])).To(MatchJSON(sent))
		},
		Entry("when Altinn has none", ``, `[]`),
		Entry("when Altinn has null", `null`, `[]`),
		Entry("when Altinn has some", `[{"category": "Kundesenter", "email": "post@example.com"}]`,
			`[{"category": "Kundesenter", "email": "post@example.com"}]`),
	)

	It("withdraws a resource that is withdrawn but still visible", func() {
		fake.resourceBody = strings.Replace(fake.resourceBody, `"status": "Completed"`, `"status": "Withdrawn"`, 1)

		_, err := client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

		Expect(err).NotTo(HaveOccurred())
		Expect(fake.writes).To(HaveLen(1))
	})

	DescribeTable("fails with ErrTaken without writing when the id is not the organisation's MaskinportenSchema",
		func(from, to string) {
			fake.resourceBody = strings.Replace(fake.resourceBody, from, to, 1)

			_, err := client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

			Expect(err).To(MatchError(altinn.ErrTaken))
			Expect(fake.writes).To(BeEmpty())
		},
		Entry("of another type", `"MaskinportenSchema"`, `"GenericAccessResource"`),
		Entry("owned by another organisation", `"123456789"`, `"987654321"`),
	)

	It("fails when Altinn responds to the write with an error", func() {
		fake.writeStatus = http.StatusInternalServerError

		_, err := client.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

		Expect(err).To(MatchError(ContainSubstring("responded 500")))
	})

	It("fails without calling Altinn when the client has no token provider", func() {
		readOnly := altinn.NewClient(fake.server.URL, fake.server.Client(), "123456789", "acme", nil)

		_, err := readOnly.WithdrawMaskinportenSchema(context.Background(), "acme-example-api")

		Expect(err).To(MatchError(ContainSubstring("needs an AccessTokenProvider")))
		Expect(fake.reads).To(BeZero())
		Expect(fake.writes).To(BeEmpty())
	})
})
