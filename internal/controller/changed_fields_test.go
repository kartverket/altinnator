package controller

import (
	"reflect"
	"strings"

	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("changedFields", func() {
	full := altinn.MaskinportenSchemaContent{
		Scopes:                []string{"acme:scope"},
		Title:                 altinn.MultilingualText{En: "Title", Nb: "Tittel", Nn: "Tittel"},
		Description:           altinn.MultilingualText{En: "Description", Nb: "Beskrivelse", Nn: "Skildring"},
		DelegationDescription: altinn.MultilingualText{En: "Delegation", Nb: "Delegering", Nn: "Delegering"},
		Homepage:              "https://example.com",
		ContactPoints:         []altinn.ContactPoint{{Category: "Support", Email: "support@example.com"}},
		Keywords:              []altinn.Keyword{{Word: "word", Language: "en"}},
	}
	fields := reflect.TypeFor[altinn.MaskinportenSchemaContent]()

	It("is given a value for every field it compares", func() {
		value := reflect.ValueOf(full)
		for i := range fields.NumField() {
			Expect(value.Field(i).IsZero()).To(BeFalse(), "give %s a value", fields.Field(i).Name)
		}
	})

	It("finds no change when Altinn has every field", func() {
		Expect(changedFields(full, inAltinn(full, ""))).To(BeEmpty())
	})

	It("names every field changed in Altinn as the spec does", func() {
		for i := range fields.NumField() {
			name := fields.Field(i).Name
			Expect(changedFields(full, inAltinn(full, name))).To(
				Equal([]string{lowerFirst(name)}), "a change to %s", name)
		}
	})
})

// inAltinn returns the resource as Altinn would have it with content, and with the field named blank left out
func inAltinn(content altinn.MaskinportenSchemaContent, blank string) *altinn.MaskinportenSchema {
	have := &altinn.MaskinportenSchema{ResourceID: "id"}
	from := reflect.ValueOf(content)
	to := reflect.ValueOf(have).Elem()
	for i := range from.NumField() {
		name := from.Type().Field(i).Name
		target := to.FieldByName(name)
		Expect(target.IsValid()).To(BeTrue(), "MaskinportenSchema has no field %s", name)
		if name != blank {
			target.Set(from.Field(i))
		}
	}
	return have
}

func lowerFirst(name string) string {
	return strings.ToLower(name[:1]) + name[1:]
}
