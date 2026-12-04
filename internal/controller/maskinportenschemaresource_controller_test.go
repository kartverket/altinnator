package controller_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"github.com/kartverket/altinnator/internal/controller"
	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type write struct {
	id      string
	content altinn.MaskinportenSchemaContent
}

type fakeRegistry struct {
	inAltinn  *altinn.MaskinportenSchema
	getErr    error
	createErr error
	updateErr error
	policyErr error
	// Whether Altinn has the policy every MaskinportenSchema gets
	hasPolicy bool
	reads     int
	created   []write
	updated   []write
	policies  []string
}

func (f *fakeRegistry) GetMaskinportenSchema(_ context.Context, id string) (*altinn.MaskinportenSchema, error) {
	f.reads++
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.inAltinn == nil {
		return nil, fmt.Errorf("resource %s: %w", id, altinn.ErrNotFound)
	}
	return f.inAltinn, nil
}

func (f *fakeRegistry) CreateMaskinportenSchema(
	_ context.Context, id string, content altinn.MaskinportenSchemaContent,
) error {
	f.created = append(f.created, write{id, content})
	return f.createErr
}

func (f *fakeRegistry) UpdateMaskinportenSchema(
	_ context.Context, id string, content altinn.MaskinportenSchemaContent,
) error {
	f.updated = append(f.updated, write{id, content})
	return f.updateErr
}

func (f *fakeRegistry) HasMaskinportenSchemaPolicy(_ context.Context, _ string) (bool, error) {
	return f.hasPolicy, nil
}

func (f *fakeRegistry) SetMaskinportenSchemaPolicy(_ context.Context, id string) error {
	f.policies = append(f.policies, id)
	return f.policyErr
}

var _ = Describe("MaskinportenSchemaResourceReconciler", func() {
	key := types.NamespacedName{Namespace: "matrikkel", Name: "brukernavn"}

	var (
		resource   *altinnatorv1alpha1.MaskinportenSchemaResource
		registry   *fakeRegistry
		kubeClient client.Client
	)

	BeforeEach(func() {
		resource = &altinnatorv1alpha1.MaskinportenSchemaResource{
			ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, Generation: 1},
			Spec: altinnatorv1alpha1.MaskinportenSchemaResourceSpec{
				ResourceID:            "kv-matrikkel-brukernavn",
				Scopes:                []string{"kartverk:matrikkel:brukernavn"},
				Title:                 altinnatorv1alpha1.MultilingualText{En: "Cadastre API", Nb: "Matrikkel API", Nn: "Matrikkel API"},
				Description:           altinnatorv1alpha1.MultilingualText{En: "The Cadastre", Nb: "Matrikkelen", Nn: "Matrikkelen"},
				DelegationDescription: altinnatorv1alpha1.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
				Homepage:              "https://kartverket.no/matrikkel",
				ContactPoints:         []altinnatorv1alpha1.ContactPoint{{Category: "Kundesenter", Email: "post@kartverket.no"}},
				Keywords:              []altinnatorv1alpha1.Keyword{{Word: "matrikkel", Language: "nb"}},
			},
		}
		registry = &fakeRegistry{}
	})

	sameAsSpec := func() *altinn.MaskinportenSchema {
		return &altinn.MaskinportenSchema{
			ResourceID:            "kv-matrikkel-brukernavn",
			Scopes:                []string{"kartverk:matrikkel:brukernavn"},
			Title:                 altinn.MultilingualText{En: "Cadastre API", Nb: "Matrikkel API", Nn: "Matrikkel API"},
			Description:           altinn.MultilingualText{En: "The Cadastre", Nb: "Matrikkelen", Nn: "Matrikkelen"},
			DelegationDescription: altinn.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
			Homepage:              "https://kartverket.no/matrikkel",
			ContactPoints:         []altinn.ContactPoint{{Category: "Kundesenter", Email: "post@kartverket.no"}},
			Keywords:              []altinn.Keyword{{Word: "matrikkel", Language: "nb"}},
		}
	}

	markReady := func() {
		resource.Status.Conditions = []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: "Synced", ObservedGeneration: 1,
			LastTransitionTime: metav1.Now(),
		}}
	}

	syncedAgo := func(ago time.Duration) {
		markReady()
		resource.Status.SynchronizationTime = &metav1.Time{Time: time.Now().Add(-ago)}
	}

	reconcile := func() (ctrl.Result, error) {
		scheme := runtime.NewScheme()
		Expect(altinnatorv1alpha1.AddToScheme(scheme)).To(Succeed())
		kubeClient = fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(resource).
			WithStatusSubresource(resource).
			Build()
		reconciler := &controller.MaskinportenSchemaResourceReconciler{Client: kubeClient, Registry: registry}
		return reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	}

	saved := func() *altinnatorv1alpha1.MaskinportenSchemaResource {
		saved := new(altinnatorv1alpha1.MaskinportenSchemaResource)
		Expect(kubeClient.Get(context.Background(), key, saved)).To(Succeed())
		return saved
	}

	readyCondition := func() *metav1.Condition {
		return meta.FindStatusCondition(saved().Status.Conditions, "Ready")
	}

	It("creates a new resource in Altinn and sets its policy", func() {
		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(Equal([]write{{"kv-matrikkel-brukernavn", altinn.MaskinportenSchemaContent{
			Scopes:                []string{"kartverk:matrikkel:brukernavn"},
			Title:                 altinn.MultilingualText{En: "Cadastre API", Nb: "Matrikkel API", Nn: "Matrikkel API"},
			Description:           altinn.MultilingualText{En: "The Cadastre", Nb: "Matrikkelen", Nn: "Matrikkelen"},
			DelegationDescription: altinn.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
			Homepage:              "https://kartverket.no/matrikkel",
			ContactPoints:         []altinn.ContactPoint{{Category: "Kundesenter", Email: "post@kartverket.no"}},
			Keywords:              []altinn.Keyword{{Word: "matrikkel", Language: "nb"}},
		}}}))
		Expect(registry.policies).To(Equal([]string{"kv-matrikkel-brukernavn"}))
		Expect(registry.updated).To(BeEmpty())
		Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status": Equal(metav1.ConditionTrue), "Reason": Equal("Synced"), "ObservedGeneration": Equal(int64(1)),
		})))
	})

	DescribeTable("updates the resource in Altinn when it differs from the spec",
		func(change func(inAltinn *altinn.MaskinportenSchema)) {
			registry.inAltinn = sameAsSpec()
			registry.hasPolicy = true
			change(registry.inAltinn)

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(registry.updated).To(HaveLen(1))
			Expect(registry.updated[0].id).To(Equal("kv-matrikkel-brukernavn"))
			Expect(registry.updated[0].content.Title.Nb).To(Equal("Matrikkel API"))
			Expect(registry.created).To(BeEmpty())
			Expect(registry.policies).To(BeEmpty())
			Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
		},
		Entry("in the scopes", func(s *altinn.MaskinportenSchema) { s.Scopes = append(s.Scopes, "kartverk:matrikkel:adresse") }),
		Entry("in the title", func(s *altinn.MaskinportenSchema) { s.Title.Nb = "Gammel tittel" }),
		Entry("in the description", func(s *altinn.MaskinportenSchema) { s.Description.En = "Old" }),
		Entry("in the delegation description", func(s *altinn.MaskinportenSchema) { s.DelegationDescription.Nn = "Gamal" }),
		Entry("in the homepage", func(s *altinn.MaskinportenSchema) { s.Homepage = "" }),
		Entry("in the contact points", func(s *altinn.MaskinportenSchema) { s.ContactPoints[0].Telephone = "08700" }),
		Entry("in the keywords", func(s *altinn.MaskinportenSchema) { s.Keywords = nil }),
	)

	It("changes nothing in Altinn when the resource and its policy match the spec", func() {
		registry.inAltinn = sameAsSpec()
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(BeEmpty())
		Expect(registry.updated).To(BeEmpty())
		Expect(registry.policies).To(BeEmpty())
	})

	DescribeTable("looks at the resource again in 8 hours when it is in sync",
		func(setUp func()) {
			setUp()

			result, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(8 * time.Hour))
		},
		Entry("after creating it", func() {}),
		Entry("after updating it", func() {
			registry.inAltinn = sameAsSpec()
			registry.inAltinn.Title.Nb = "Gammel tittel"
		}),
		Entry("when it already matches the spec", func() {
			registry.inAltinn = sameAsSpec()
			registry.hasPolicy = true
		}),
	)

	It("does not read Altinn when the last sync is less than 7 days old and the spec is unchanged", func() {
		syncedAgo(6 * 24 * time.Hour)

		result, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.reads).To(BeZero())
		Expect(result.RequeueAfter).To(Equal(8 * time.Hour))
	})

	DescribeTable("reads Altinn again",
		func(setUp func()) {
			registry.inAltinn = sameAsSpec()
			registry.hasPolicy = true
			setUp()

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(registry.reads).To(Equal(1))
		},
		Entry("when the last sync is more than 7 days old", func() { syncedAgo(8 * 24 * time.Hour) }),
		Entry("when the spec has changed", func() {
			syncedAgo(time.Hour)
			resource.Generation = 2
		}),
		Entry("when the resync annotation is set", func() {
			syncedAgo(time.Hour)
			resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
		}),
		Entry("when it has never been synced", func() { markReady() }),
		Entry("when it is not ready", func() {
			syncedAgo(time.Hour)
			resource.Status.Conditions[0].Status = metav1.ConditionFalse
		}),
	)

	It("records when it synced", func() {
		syncedAgo(8 * 24 * time.Hour)
		registry.inAltinn = sameAsSpec()
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(saved().Status.SynchronizationTime.Time).To(BeTemporally("~", time.Now(), time.Minute))
	})

	It("removes the resync annotation after syncing", func() {
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true", "team": "matrikkel"}

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(saved().Annotations).To(Equal(map[string]string{"team": "matrikkel"}))
	})

	It("removes the resync annotation when Altinn will never take the resource", func() {
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
		registry.createErr = fmt.Errorf("responded 400: %w", altinn.ErrRejected)

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(saved().Annotations).NotTo(HaveKey("altinnator.kartverket.no/resync"))
	})

	It("keeps the resync annotation and the time of the last sync when the sync fails", func() {
		syncedAgo(time.Hour)
		lastSync := resource.Status.SynchronizationTime.Rfc3339Copy()
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
		registry.getErr = errors.New("reading resource kv-matrikkel-brukernavn from Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(HaveOccurred())
		Expect(saved().Annotations).To(HaveKey("altinnator.kartverket.no/resync"))
		Expect(saved().Status.SynchronizationTime.Time).To(BeTemporally("==", lastSync.Time))
	})

	It("corrects a change made directly in Altinn on the next check", func() {
		registry.inAltinn = sameAsSpec()
		registry.hasPolicy = true
		_, err := reconcile()
		Expect(err).NotTo(HaveOccurred())
		Expect(registry.updated).To(BeEmpty())

		registry.inAltinn.Title.Nb = "Endret i Altinn"
		_, err = reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.updated).To(HaveLen(1))
		Expect(registry.updated[0].content.Title.Nb).To(Equal("Matrikkel API"))
	})

	It("sets the policy again when it was changed in Altinn after the resource was ready", func() {
		markReady()
		registry.inAltinn = sameAsSpec()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(BeEmpty())
		Expect(registry.updated).To(BeEmpty())
		Expect(registry.policies).To(Equal([]string{"kv-matrikkel-brukernavn"}))
		Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("sets the policy when it creates the resource again after it was ready", func() {
		markReady()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(HaveLen(1))
		Expect(registry.policies).To(Equal([]string{"kv-matrikkel-brukernavn"}))
		Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	DescribeTable("shows in the status, without trying again, when Altinn will never take the resource",
		func(setUp func(), reason, message string) {
			setUp()

			result, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(result.IsZero()).To(BeTrue())
			Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
				"Status":  Equal(metav1.ConditionFalse),
				"Reason":  Equal(reason),
				"Message": ContainSubstring(message),
			})))
		},
		Entry("when Altinn rejects a new resource", func() {
			registry.createErr = fmt.Errorf(`responded 400: {"errors":{"Title":["Missing title in nn"]}}: %w`, altinn.ErrRejected)
		}, "Rejected", "Missing title in nn"),
		Entry("when Altinn rejects a changed resource", func() {
			registry.inAltinn = sameAsSpec()
			registry.inAltinn.Title.Nb = "Gammel tittel"
			registry.updateErr = fmt.Errorf(`responded 400: {"errors":{"Title":["Missing title in nn"]}}: %w`, altinn.ErrRejected)
		}, "Rejected", "Missing title in nn"),
		Entry("when the resource is withdrawn in Altinn", func() {
			registry.inAltinn = sameAsSpec()
			registry.inAltinn.Status = "Withdrawn"
		}, "Withdrawn", "withdrawn"),
		Entry("when another resource has the id", func() {
			registry.getErr = fmt.Errorf("resource kv-matrikkel-brukernavn is a MaskinportenSchema owned by 974760223: %w",
				altinn.ErrTaken)
		}, "Taken", "owned by 974760223"),
	)

	DescribeTable("writes nothing to a resource withdrawn in Altinn",
		func(change func(inAltinn *altinn.MaskinportenSchema)) {
			registry.inAltinn = sameAsSpec()
			registry.inAltinn.Status = "Withdrawn"
			change(registry.inAltinn)

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(registry.created).To(BeEmpty())
			Expect(registry.updated).To(BeEmpty())
			Expect(registry.policies).To(BeEmpty())
		},
		Entry("when it matches the spec", func(*altinn.MaskinportenSchema) {}),
		Entry("when it differs from the spec", func(s *altinn.MaskinportenSchema) { s.Title.Nb = "Gammel tittel" }),
	)

	It("does not set the policy when Altinn rejects the new resource", func() {
		registry.createErr = fmt.Errorf("responded 400: %w", altinn.ErrRejected)

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.policies).To(BeEmpty())
	})

	It("shows the error in the status and tries again when Altinn fails", func() {
		registry.createErr = errors.New("creating resource kv-matrikkel-brukernavn in Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(MatchError(ContainSubstring("responded 503")))
		Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status":  Equal(metav1.ConditionFalse),
			"Reason":  Equal("Failed"),
			"Message": ContainSubstring("responded 503"),
		})))
	})

	It("sets the policy on the next try when setting it failed after the resource was created", func() {
		registry.policyErr = errors.New("setting the policy of resource kv-matrikkel-brukernavn in Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(MatchError(ContainSubstring("responded 503")))
		Expect(registry.created).To(HaveLen(1))
		Expect(readyCondition().Reason).To(Equal("Failed"))

		registry.inAltinn = sameAsSpec()
		registry.policyErr = nil
		_, err = reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(HaveLen(1))
		Expect(registry.updated).To(BeEmpty())
		Expect(registry.policies).To(Equal([]string{"kv-matrikkel-brukernavn", "kv-matrikkel-brukernavn"}))
		Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("does nothing when the MaskinportenSchemaResource is gone", func() {
		scheme := runtime.NewScheme()
		Expect(altinnatorv1alpha1.AddToScheme(scheme)).To(Succeed())
		reconciler := &controller.MaskinportenSchemaResourceReconciler{
			Client:   fake.NewClientBuilder().WithScheme(scheme).Build(),
			Registry: registry,
		}

		_, err := reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(BeEmpty())
	})
})
