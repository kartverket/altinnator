package altinn_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type policyRequest struct {
	method        string
	path          string
	authorization string
	contentType   string
	formName      string
	fileName      string
	fileType      string
	policy        string
}

var _ = Describe("Client.SetMaskinportenSchemaPolicy", func() {
	var (
		resourceStatus int
		resourceBody   string
		policyStatus   int
		reads          int
		writes         []policyRequest
		tokenProvider  *fakeTokenProvider
		server         *httptest.Server
		client         *altinn.Client
	)

	BeforeEach(func() {
		resourceStatus = http.StatusOK
		resourceBody = matrikkelBrukernavn
		policyStatus = http.StatusCreated
		reads, writes = 0, nil
		tokenProvider = &fakeTokenProvider{}
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				reads++
				w.WriteHeader(resourceStatus)
				_, _ = w.Write([]byte(resourceBody))
				return
			}
			write := policyRequest{
				method:        r.Method,
				path:          r.URL.Path,
				authorization: r.Header.Get("Authorization"),
				contentType:   r.Header.Get("Content-Type"),
			}
			if form, err := r.MultipartReader(); err == nil {
				if part, err := form.NextPart(); err == nil {
					policy, _ := io.ReadAll(part)
					write.formName, write.fileName = part.FormName(), part.FileName()
					write.fileType, write.policy = part.Header.Get("Content-Type"), string(policy)
				}
			}
			writes = append(writes, write)
			w.WriteHeader(policyStatus)
		}))
		DeferCleanup(server.Close)
		client = altinn.NewClient(server.URL, server.Client(), "123456789", "kv", tokenProvider)
	})

	It("puts the policy as the form file policyFile, with a token", func() {
		err := client.SetMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).NotTo(HaveOccurred())
		Expect(writes).To(HaveLen(1))
		Expect(writes[0].method).To(Equal(http.MethodPut))
		Expect(writes[0].path).To(Equal("/resourceregistry/api/v1/resource/kv-matrikkel-brukernavn/policy"))
		Expect(writes[0].authorization).To(Equal("Bearer test-token"))
		Expect(writes[0].contentType).To(HavePrefix("multipart/form-data; boundary="))
		Expect(writes[0].formName).To(Equal("policyFile"))
		Expect(writes[0].fileName).To(Equal("policy.xml"))
		Expect(writes[0].fileType).To(Equal("application/xml"))
	})

	It("sends the fixed policy for the id", func() {
		err := client.SetMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).NotTo(HaveOccurred())
		Expect(writes).To(HaveLen(1))
		Expect(writes[0].policy).To(Equal(matrikkelBrukernavnPolicy))
	})

	It("fails with ErrNotFound without writing when Kartverket has no MaskinportenSchema with the id", func() {
		resourceStatus = http.StatusNotFound

		err := client.SetMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).To(MatchError(altinn.ErrNotFound))
		Expect(writes).To(BeEmpty())
	})

	It("fails with ErrTaken without writing when the id is another kind of resource", func() {
		resourceBody = strings.Replace(matrikkelBrukernavn, `"MaskinportenSchema"`, `"GenericAccessResource"`, 1)

		err := client.SetMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).To(MatchError(altinn.ErrTaken))
		Expect(writes).To(BeEmpty())
	})

	It("tells the token provider when Altinn refuses the token", func() {
		policyStatus = http.StatusUnauthorized

		err := client.SetMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).To(MatchError(ContainSubstring("responded 401")))
		Expect(tokenProvider.refused).To(Equal([]string{"test-token"}))
	})

	It("fails without calling Altinn when the client has no token provider", func() {
		readOnly := altinn.NewClient(server.URL, server.Client(), "123456789", "kv", nil)

		err := readOnly.SetMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).To(MatchError(ContainSubstring("needs an AccessTokenProvider")))
		Expect(reads).To(BeZero())
		Expect(writes).To(BeEmpty())
	})
})

var _ = Describe("Client.HasMaskinportenSchemaPolicy", func() {
	var (
		policyStatus int
		policyBody   string
		requests     []*http.Request
		client       *altinn.Client
	)

	BeforeEach(func() {
		policyStatus = http.StatusOK
		policyBody = matrikkelBrukernavnPolicy
		requests = nil
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r)
			w.WriteHeader(policyStatus)
			_, _ = w.Write([]byte(policyBody))
		}))
		DeferCleanup(server.Close)
		client = altinn.NewClient(server.URL, server.Client(), "123456789", "kv", nil)
	})

	It("reports true when Altinn has the fixed policy for the id, read without a token", func() {
		hasPolicy, err := client.HasMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).NotTo(HaveOccurred())
		Expect(hasPolicy).To(BeTrue())
		Expect(requests).To(HaveLen(1))
		Expect(requests[0].Method).To(Equal(http.MethodGet))
		Expect(requests[0].URL.Path).To(Equal("/resourceregistry/api/v1/resource/kv-matrikkel-brukernavn/policy"))
		Expect(requests[0].Header.Get("Authorization")).To(BeEmpty())
	})

	It("reports false when the policy in Altinn has been changed", func() {
		policyBody = strings.Replace(matrikkelBrukernavnPolicy, "#integer\">3<", "#integer\">2<", 1)

		hasPolicy, err := client.HasMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).NotTo(HaveOccurred())
		Expect(hasPolicy).To(BeFalse())
	})

	It("reports false when Altinn has no policy for the id", func() {
		policyStatus, policyBody = http.StatusNotFound, "Unable to find requested policy"

		hasPolicy, err := client.HasMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).NotTo(HaveOccurred())
		Expect(hasPolicy).To(BeFalse())
	})

	It("fails with Altinn's answer when Altinn fails", func() {
		policyStatus, policyBody = http.StatusServiceUnavailable, "Service Unavailable"

		_, err := client.HasMaskinportenSchemaPolicy(context.Background(), "kv-matrikkel-brukernavn")

		Expect(err).To(MatchError(ContainSubstring("responded 503: Service Unavailable")))
	})

	It("fails without calling Altinn when the id is one of Altinn's routes", func() {
		_, err := client.HasMaskinportenSchemaPolicy(context.Background(), "search")

		Expect(err).To(HaveOccurred())
		Expect(requests).To(BeEmpty())
	})
})

//nolint:lll
const matrikkelBrukernavnPolicy = `<?xml version="1.0" encoding="utf-8"?>
<xacml:Policy xmlns:xacml="urn:oasis:names:tc:xacml:3.0:core:schema:wd-17" PolicyId="urn:maskinportenschema:kv-matrikkel-brukernavn:1" Version="1.0" RuleCombiningAlgId="urn:oasis:names:tc:xacml:3.0:rule-combining-algorithm:deny-overrides">
  <xacml:Target />
  <xacml:Rule RuleId="urn:maskinportenschema:kv-matrikkel-brukernavn:1:1" Effect="Permit">
    <xacml:Description>MaskinportenSchema resource policy for; kv-matrikkel-brukernavn for access package; maskinporten-scopes to have access to actions; ScopeAccess</xacml:Description>
    <xacml:Target>
      <xacml:AnyOf>
        <xacml:AllOf>
          <xacml:Match MatchId="urn:oasis:names:tc:xacml:3.0:function:string-equal-ignore-case">
            <xacml:AttributeValue DataType="http://www.w3.org/2001/XMLSchema#string">maskinporten-scopes</xacml:AttributeValue>
            <xacml:AttributeDesignator AttributeId="urn:altinn:accesspackage" Category="urn:oasis:names:tc:xacml:1.0:subject-category:access-subject" DataType="http://www.w3.org/2001/XMLSchema#string" MustBePresent="false" />
          </xacml:Match>
        </xacml:AllOf>
      </xacml:AnyOf>
      <xacml:AnyOf>
        <xacml:AllOf>
          <xacml:Match MatchId="urn:oasis:names:tc:xacml:1.0:function:string-equal">
            <xacml:AttributeValue DataType="http://www.w3.org/2001/XMLSchema#string">kv-matrikkel-brukernavn</xacml:AttributeValue>
            <xacml:AttributeDesignator AttributeId="urn:altinn:resource" Category="urn:oasis:names:tc:xacml:3.0:attribute-category:resource" DataType="http://www.w3.org/2001/XMLSchema#string" MustBePresent="false" />
          </xacml:Match>
        </xacml:AllOf>
      </xacml:AnyOf>
      <xacml:AnyOf>
        <xacml:AllOf>
          <xacml:Match MatchId="urn:oasis:names:tc:xacml:3.0:function:string-equal-ignore-case">
            <xacml:AttributeValue DataType="http://www.w3.org/2001/XMLSchema#string">ScopeAccess</xacml:AttributeValue>
            <xacml:AttributeDesignator AttributeId="urn:oasis:names:tc:xacml:1.0:action:action-id" Category="urn:oasis:names:tc:xacml:3.0:attribute-category:action" DataType="http://www.w3.org/2001/XMLSchema#string" MustBePresent="false" />
          </xacml:Match>
        </xacml:AllOf>
      </xacml:AnyOf>
    </xacml:Target>
  </xacml:Rule>
  <xacml:ObligationExpressions>
    <xacml:ObligationExpression FulfillOn="Permit" ObligationId="urn:maskinportenschema:kv-matrikkel-brukernavn:obligation:1">
      <xacml:AttributeAssignmentExpression AttributeId="urn:maskinportenschema:kv-matrikkel-brukernavn:obligation-assignment:1" Category="urn:altinn:minimum-authenticationlevel">
        <xacml:AttributeValue DataType="http://www.w3.org/2001/XMLSchema#integer">3</xacml:AttributeValue>
      </xacml:AttributeAssignmentExpression>
    </xacml:ObligationExpression>
  </xacml:ObligationExpressions>
</xacml:Policy>`
