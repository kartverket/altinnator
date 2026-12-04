package altinnmock_test

import (
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Changing a resource directly in the mock", func() {
	It("adds a version that Altinn's API then returns, like a change in Altinn Studio", func() {
		Expect(mock.SetResource(resource("kv-test"))).To(Succeed())
		first, _ := mock.Resource("kv-test")
		changed := resource("kv-test")
		changed["status"] = "Active"

		Expect(mock.SetResource(changed)).To(Succeed())

		Expect(fetch("kv-test")).To(HaveKeyWithValue("status", "Active"))
		second, _ := mock.Resource("kv-test")
		Expect(second["versionId"]).To(BeNumerically(">", first["versionId"]))
		Expect(second["createdAt"]).To(Equal(first["createdAt"]))
	})

	It("keeps the resource as Altinn would, without Altinn's checks", func() {
		incomplete := map[string]any{"identifier": "kv-test", "somethingElse": "x"}

		Expect(mock.SetResource(incomplete)).To(Succeed())

		stored, found := mock.Resource("kv-test")
		Expect(found).To(BeTrue())
		Expect(stored).NotTo(HaveKey("somethingElse"))
		Expect(stored).To(HaveKeyWithValue("delegable", true))
	})

	It("refuses a resource without an identifier", func() {
		Expect(mock.SetResource(map[string]any{"title": texts("kv-test")})).To(HaveOccurred())
	})

	It("refuses a resource that is not JSON, and keeps none of it", func() {
		unencodable := resource("kv-test")
		unencodable["status"] = make(chan int)

		Expect(mock.SetResource(unencodable)).To(HaveOccurred())

		_, found := mock.Resource("kv-test")
		Expect(found).To(BeFalse())
	})

	It("finds no resource that was never made", func() {
		_, found := mock.Resource("kv-nothing")

		Expect(found).To(BeFalse())
	})

	It("gives a resource a policy that Altinn's API then returns, without Altinn's checks", func() {
		Expect(mock.SetResource(resource("kv-test"))).To(Succeed())

		Expect(mock.SetPolicy("kv-test", []byte("not xml"))).To(Succeed())

		Expect(readPolicy("kv-test").body).To(Equal("not xml"))
	})

	It("refuses a policy for a resource it does not have", func() {
		Expect(mock.SetPolicy("kv-nothing", []byte("not xml"))).To(HaveOccurred())
	})
})

func put(path, body string) response {
	return send(http.MethodPut, path, strings.NewReader(body), nil)
}

var _ = Describe("Changing a resource in the mock over HTTP, as tests in a cluster do", func() {
	It("sets the resource like SetResource, without a token", func() {
		Expect(mock.SetResource(resource("kv-test"))).To(Succeed())
		first, _ := mock.Resource("kv-test")

		answer := put("/mock/resource/kv-test", `{"identifier": "kv-test", "status": "Withdrawn"}`)

		Expect(answer.status).To(Equal(http.StatusNoContent))
		Expect(fetch("kv-test")).To(HaveKeyWithValue("status", "Withdrawn"))
		Expect(fetch("kv-test")).NotTo(HaveKey("title"))
		Expect(fetch("kv-test")["versionId"]).To(BeNumerically(">", first["versionId"]))
	})

	It("makes a resource it does not have", func() {
		Expect(put("/mock/resource/kv-test", `{"identifier": "kv-test"}`).status).To(Equal(http.StatusNoContent))

		Expect(fetch("kv-test")).To(HaveKeyWithValue("identifier", "kv-test"))
	})

	DescribeTable("refuses a resource that is not the one in the path",
		func(body string) {
			answer := put("/mock/resource/kv-test", body)

			Expect(answer.status).To(Equal(http.StatusBadRequest))
			_, found := mock.Resource("kv-test")
			Expect(found).To(BeFalse())
		},
		Entry("another identifier", `{"identifier": "kv-other"}`),
		Entry("no identifier", `{"status": "Withdrawn"}`),
		Entry("not JSON", `not json`),
	)

	It("sets the policy like SetPolicy, without a token", func() {
		Expect(mock.SetResource(resource("kv-test"))).To(Succeed())

		answer := put("/mock/resource/kv-test/policy", "not xml")

		Expect(answer.status).To(Equal(http.StatusNoContent))
		Expect(readPolicy("kv-test").body).To(Equal("not xml"))
	})

	It("refuses a policy for a resource it does not have", func() {
		Expect(put("/mock/resource/kv-nothing/policy", "not xml").status).To(Equal(http.StatusNotFound))
	})
})
