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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

type write struct {
	id      string
	content altinn.MaskinportenSchemaContent
}

type fakeRegistry struct {
	inAltinn *altinn.MaskinportenSchema
	getErr   error
	// Error from checking the policy in Altinn
	policyCheckErr error
	createErr      error
	updateErr      error
	policyErr      error
	withdrawErr    error
	// Whether Altinn has the policy every MaskinportenSchema gets
	hasPolicy bool
	reads     int
	created   []write
	updated   []write
	policies  []string
	withdrawn []string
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
	return f.hasPolicy, f.policyCheckErr
}

func (f *fakeRegistry) SetMaskinportenSchemaPolicy(_ context.Context, id string) error {
	f.policies = append(f.policies, id)
	return f.policyErr
}

func (f *fakeRegistry) WithdrawMaskinportenSchema(_ context.Context, id string) (bool, error) {
	f.withdrawn = append(f.withdrawn, id)
	return f.withdrawErr == nil, f.withdrawErr
}

var _ = Describe("MaskinportenSchemaResourceReconciler", func() {
	key := types.NamespacedName{Namespace: "team", Name: "example-api"}

	var (
		resource     *altinnatorv1alpha1.MaskinportenSchemaResource
		registry     *fakeRegistry
		recorder     *events.FakeRecorder
		interceptors interceptor.Funcs
		kubeClient   client.Client
	)

	BeforeEach(func() {
		resource = &altinnatorv1alpha1.MaskinportenSchemaResource{
			ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, Generation: 1},
			Spec: altinnatorv1alpha1.MaskinportenSchemaResourceSpec{
				ResourceID:            "acme-example-api",
				Scopes:                []string{"acme:example:read"},
				Title:                 altinnatorv1alpha1.MultilingualText{En: "Example API", Nb: "Eksempel-API", Nn: "Eksempel-API"},
				Description:           altinnatorv1alpha1.MultilingualText{En: "An API to test with", Nb: "Et API å teste med", Nn: "Eit API å teste med"},
				DelegationDescription: altinnatorv1alpha1.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
				Homepage:              "https://example.no/api",
				ContactPoints:         []altinnatorv1alpha1.ContactPoint{{Category: "Kundesenter", Email: "support@example.no"}},
				Keywords:              []altinnatorv1alpha1.Keyword{{Word: "eksempel", Language: "nb"}},
			},
		}
		registry = &fakeRegistry{}
		recorder = events.NewFakeRecorder(10)
		interceptors = interceptor.Funcs{}
		kubeClient = nil
	})

	sameAsSpec := func() *altinn.MaskinportenSchema {
		return &altinn.MaskinportenSchema{
			ResourceID:            "acme-example-api",
			Scopes:                []string{"acme:example:read"},
			Title:                 altinn.MultilingualText{En: "Example API", Nb: "Eksempel-API", Nn: "Eksempel-API"},
			Description:           altinn.MultilingualText{En: "An API to test with", Nb: "Et API å teste med", Nn: "Eit API å teste med"},
			DelegationDescription: altinn.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
			Homepage:              "https://example.no/api",
			ContactPoints:         []altinn.ContactPoint{{Category: "Kundesenter", Email: "support@example.no"}},
			Keywords:              []altinn.Keyword{{Word: "eksempel", Language: "nb"}},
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

	// The client is kept between calls, so a call sees what the calls before it saved
	reconcile := func() (ctrl.Result, error) {
		if kubeClient == nil {
			scheme := runtime.NewScheme()
			Expect(altinnatorv1alpha1.AddToScheme(scheme)).To(Succeed())
			kubeClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(resource).
				WithStatusSubresource(resource).
				WithInterceptorFuncs(interceptors).
				Build()
		}
		reconciler := &controller.MaskinportenSchemaResourceReconciler{
			Client: kubeClient, Registry: registry, Recorder: recorder,
		}
		return reconciler.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	}

	withdrawOnDelete := func() {
		resource.Spec.DeletionPolicy = altinnatorv1alpha1.DeletionPolicyWithdraw
	}

	markDeleting := func() {
		withdrawOnDelete()
		resource.Finalizers = []string{"altinnator.kartverket.no/withdraw"}
		resource.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	}

	savedFinalizers := func() []string {
		saved := new(altinnatorv1alpha1.MaskinportenSchemaResource)
		Expect(kubeClient.Get(context.Background(), key, saved)).To(Succeed())
		return saved.Finalizers
	}

	isGone := func() bool {
		err := kubeClient.Get(context.Background(), key, new(altinnatorv1alpha1.MaskinportenSchemaResource))
		return apierrors.IsNotFound(err)
	}

	saved := func() *altinnatorv1alpha1.MaskinportenSchemaResource {
		saved := new(altinnatorv1alpha1.MaskinportenSchemaResource)
		Expect(kubeClient.Get(context.Background(), key, saved)).To(Succeed())
		return saved
	}

	readyCondition := func() *metav1.Condition {
		return meta.FindStatusCondition(saved().Status.Conditions, "Ready")
	}

	driftCondition := func() *metav1.Condition {
		return meta.FindStatusCondition(saved().Status.Conditions, "DriftCorrected")
	}

	markFailed := func(message string) {
		resource.Status.Conditions[0].Status = metav1.ConditionFalse
		resource.Status.Conditions[0].Reason = "Failed"
		resource.Status.Conditions[0].Message = message
	}

	markNoDrift := func() {
		resource.Status.Conditions = append(resource.Status.Conditions, metav1.Condition{
			Type: "DriftCorrected", Status: metav1.ConditionFalse, Reason: "MatchesSpec",
			Message: "Found no changes made in Altinn at the last sync", ObservedGeneration: 1,
			LastTransitionTime: metav1.Now(),
		})
	}

	markDriftCorrected := func() {
		resource.Status.Conditions = append(resource.Status.Conditions, metav1.Condition{
			Type: "DriftCorrected", Status: metav1.ConditionTrue, Reason: "ChangedInAltinn",
			Message: "Overwrote changes made in Altinn to: title", ObservedGeneration: 1, LastTransitionTime: metav1.Now(),
		})
	}

	It("adds the finalizer before it changes anything in Altinn when deletion is to withdraw the resource", func() {
		withdrawOnDelete()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(savedFinalizers()).To(Equal([]string{"altinnator.kartverket.no/withdraw"}))
	})

	It("adds no finalizer when deletion is to retain the resource in Altinn", func() {
		resource.Spec.DeletionPolicy = altinnatorv1alpha1.DeletionPolicyRetain

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(savedFinalizers()).To(BeEmpty())
		Expect(registry.created).To(HaveLen(1))
	})

	It("removes the finalizer when the deletionPolicy changes to Retain", func() {
		resource.Spec.DeletionPolicy = altinnatorv1alpha1.DeletionPolicyRetain
		resource.Finalizers = []string{"altinnator.kartverket.no/withdraw"}

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(savedFinalizers()).To(BeEmpty())
	})

	It("does not touch Altinn when the finalizer cannot be added", func() {
		withdrawOnDelete()
		conflict := errors.New("conflict")
		interceptors.Update = func(
			context.Context, client.WithWatch, client.Object, ...client.UpdateOption,
		) error {
			return conflict
		}

		_, err := reconcile()

		Expect(err).To(MatchError(conflict))
		Expect(err).To(MatchError(ContainSubstring("failed to set finalizer")))
		Expect(registry.created).To(BeEmpty())
	})

	It("creates a new resource in Altinn and sets its policy", func() {
		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(Equal([]write{{"acme-example-api", altinn.MaskinportenSchemaContent{
			Scopes:                []string{"acme:example:read"},
			Title:                 altinn.MultilingualText{En: "Example API", Nb: "Eksempel-API", Nn: "Eksempel-API"},
			Description:           altinn.MultilingualText{En: "An API to test with", Nb: "Et API å teste med", Nn: "Eit API å teste med"},
			DelegationDescription: altinn.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
			Homepage:              "https://example.no/api",
			ContactPoints:         []altinn.ContactPoint{{Category: "Kundesenter", Email: "support@example.no"}},
			Keywords:              []altinn.Keyword{{Word: "eksempel", Language: "nb"}},
		}}}))
		Expect(registry.policies).To(Equal([]string{"acme-example-api"}))
		Expect(registry.updated).To(BeEmpty())
		Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status": Equal(metav1.ConditionTrue), "Reason": Equal("Synced"), "ObservedGeneration": Equal(int64(1)),
		})))
	})

	It("withdraws the resource in Altinn and lets the MaskinportenSchemaResource go", func() {
		markDeleting()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.withdrawn).To(Equal([]string{"acme-example-api"}))
		Expect(isGone()).To(BeTrue())
	})

	It("keeps the MaskinportenSchemaResource and tries again when withdrawing fails", func() {
		markDeleting()
		registry.withdrawErr = errors.New("withdrawing resource acme-example-api in Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(MatchError(ContainSubstring("responded 503")))
		Expect(savedFinalizers()).To(ContainElement("altinnator.kartverket.no/withdraw"))
		Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status":  Equal(metav1.ConditionFalse),
			"Reason":  Equal("WithdrawFailed"),
			"Message": ContainSubstring("responded 503"),
		})))
	})

	It("keeps the MaskinportenSchemaResource but does not try again when Altinn rejects the withdrawal", func() {
		markDeleting()
		registry.withdrawErr = fmt.Errorf(`responded 400: {"errors":{"Title":["Missing title in nn"]}}: %w`,
			altinn.ErrRejected)

		result, err := reconcile()
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(ctrl.Result{}))
		// As after a restart, when every MaskinportenSchemaResource is reconciled again
		_, err = reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.withdrawn).To(HaveLen(1))
		Expect(savedFinalizers()).To(ContainElement("altinnator.kartverket.no/withdraw"))
		Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status":  Equal(metav1.ConditionFalse),
			"Reason":  Equal("WithdrawRejected"),
			"Message": ContainSubstring("Missing title in nn"),
		})))
	})

	It("tries a rejected withdrawal again when the spec has changed", func() {
		markDeleting()
		resource.Generation = 2
		resource.Status.Conditions = []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionFalse, Reason: "WithdrawRejected", ObservedGeneration: 1,
			LastTransitionTime: metav1.Now(),
		}}

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.withdrawn).To(Equal([]string{"acme-example-api"}))
		Expect(isGone()).To(BeTrue())
	})

	It("leaves the resource in Altinn and lets the MaskinportenSchemaResource go when the deletionPolicy is Retain",
		func() {
			markDeleting()
			resource.Spec.DeletionPolicy = altinnatorv1alpha1.DeletionPolicyRetain

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(registry.withdrawn).To(BeEmpty())
			Expect(isGone()).To(BeTrue())
		})

	DescribeTable("lets the MaskinportenSchemaResource go when Altinn has nothing of ours to withdraw",
		func(withdrawErr error) {
			markDeleting()
			registry.withdrawErr = withdrawErr

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(isGone()).To(BeTrue())
		},
		Entry("when the resource was never created",
			fmt.Errorf("resource acme-example-api: %w", altinn.ErrNotFound)),
		Entry("when another resource has the id",
			fmt.Errorf("resource acme-example-api: %w", altinn.ErrTaken)),
	)

	It("does not sync a MaskinportenSchemaResource that is being deleted", func() {
		markDeleting()
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Gammel tittel"

		_, _ = reconcile()

		Expect(registry.created).To(BeEmpty())
		Expect(registry.updated).To(BeEmpty())
		Expect(registry.policies).To(BeEmpty())
	})

	It("does not withdraw anything in Altinn when the resource is not being deleted", func() {
		_, _ = reconcile()

		Expect(registry.withdrawn).To(BeEmpty())
	})

	DescribeTable("updates the resource in Altinn when it differs from the spec",
		func(change func(inAltinn *altinn.MaskinportenSchema)) {
			registry.inAltinn = sameAsSpec()
			registry.hasPolicy = true
			change(registry.inAltinn)

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(registry.updated).To(HaveLen(1))
			Expect(registry.updated[0].id).To(Equal("acme-example-api"))
			Expect(registry.updated[0].content.Title.Nb).To(Equal("Eksempel-API"))
			Expect(registry.created).To(BeEmpty())
			Expect(registry.policies).To(BeEmpty())
			Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
		},
		Entry("in the scopes", func(s *altinn.MaskinportenSchema) { s.Scopes = append(s.Scopes, "acme:example:write") }),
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
		Entry("when the last sync failed", func() {
			syncedAgo(time.Hour)
			resource.Status.Conditions[0].Status = metav1.ConditionFalse
			resource.Status.Conditions[0].Reason = "Failed"
		}),
		Entry("when Altinn would not take it, but the spec has changed", func() {
			syncedAgo(time.Hour)
			resource.Status.Conditions[0].Status = metav1.ConditionFalse
			resource.Status.Conditions[0].Reason = "Rejected"
			resource.Generation = 2
		}),
		Entry("when Altinn would not take it, but the resync annotation is set", func() {
			syncedAgo(time.Hour)
			resource.Status.Conditions[0].Status = metav1.ConditionFalse
			resource.Status.Conditions[0].Reason = "Rejected"
			resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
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
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true", "team": "example"}

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(saved().Annotations).To(Equal(map[string]string{"team": "example"}))
	})

	It("removes the resync annotation when Altinn will never take the resource", func() {
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
		registry.createErr = fmt.Errorf("responded 400: %w", altinn.ErrRejected)

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(saved().Annotations).NotTo(HaveKey("altinnator.kartverket.no/resync"))
	})

	It("keeps an annotation added during the sync, and tries again", func() {
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
		interceptors.Patch = func(
			ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption,
		) error {
			current := new(altinnatorv1alpha1.MaskinportenSchemaResource)
			Expect(c.Get(ctx, key, current)).To(Succeed())
			current.Annotations["team"] = "example"
			Expect(c.Update(ctx, current)).To(Succeed())
			return c.Patch(ctx, obj, patch, opts...)
		}

		_, err := reconcile()

		Expect(saved().Annotations).To(Equal(map[string]string{
			"altinnator.kartverket.no/resync": "true", "team": "example",
		}))
		Expect(err).To(HaveOccurred())
	})

	It("keeps the resync annotation and the time of the last sync when the sync fails", func() {
		syncedAgo(time.Hour)
		lastSync := resource.Status.SynchronizationTime.Rfc3339Copy()
		resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
		registry.getErr = errors.New("reading resource acme-example-api from Altinn: responded 503")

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
		stale := saved()
		stale.Status.SynchronizationTime = &metav1.Time{Time: time.Now().Add(-8 * 24 * time.Hour)}
		Expect(kubeClient.Status().Update(context.Background(), stale)).To(Succeed())
		_, err = reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.updated).To(HaveLen(1))
		Expect(registry.updated[0].content.Title.Nb).To(Equal("Eksempel-API"))
	})

	DescribeTable("shows a change made in Altinn that it overwrote",
		func(change func(), fields string) {
			markReady()
			registry.inAltinn = sameAsSpec()
			registry.hasPolicy = true
			change()

			_, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(recorder.Events).To(Receive(Equal("Warning ChangedInAltinn Overwrote changes made in Altinn to: " + fields)))
			Expect(driftCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
				"Status":             Equal(metav1.ConditionTrue),
				"Reason":             Equal("ChangedInAltinn"),
				"Message":            Equal("Overwrote changes made in Altinn to: " + fields),
				"ObservedGeneration": Equal(int64(1)),
			})))
			Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
				"Status": Equal(metav1.ConditionTrue), "Reason": Equal("Synced"),
			})))
		},
		Entry("in the title", func() { registry.inAltinn.Title.Nb = "Endret i Altinn" }, "title"),
		Entry("in the policy", func() { registry.hasPolicy = false }, "policy"),
		Entry("in several fields and the policy", func() {
			registry.inAltinn.Keywords = nil
			registry.inAltinn.Scopes = nil
			registry.hasPolicy = false
		}, "scopes, keywords, policy"),
	)

	It("does not count a changed spec as drift", func() {
		markReady()
		resource.Generation = 2
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Endret i Altinn"
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(recorder.Events).NotTo(Receive())
		Expect(driftCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status": Equal(metav1.ConditionFalse), "Reason": Equal("MatchesSpec"),
		})))
	})

	It("does not count creating the resource again as drift", func() {
		markReady()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(HaveLen(1))
		Expect(recorder.Events).NotTo(Receive())
		Expect(driftCondition().Status).To(Equal(metav1.ConditionFalse))
	})

	It("does not count the first sync as drift", func() {
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Eksisterende tekst i Altinn"
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(recorder.Events).NotTo(Receive())
		Expect(driftCondition().Status).To(Equal(metav1.ConditionFalse))
	})

	It("shows that Altinn matches the spec again", func() {
		markReady()
		markDriftCorrected()
		registry.inAltinn = sameAsSpec()
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(recorder.Events).NotTo(Receive())
		Expect(driftCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status": Equal(metav1.ConditionFalse), "Reason": Equal("MatchesSpec"),
		})))
	})

	It("shows drift it overwrote even when a later step fails", func() {
		markReady()
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Endret i Altinn"
		registry.policyCheckErr = errors.New("reading policy of acme-example-api from Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(HaveOccurred())
		Expect(recorder.Events).To(Receive(Equal("Warning ChangedInAltinn Overwrote changes made in Altinn to: title")))
		Expect(driftCondition().Status).To(Equal(metav1.ConditionTrue))
		Expect(readyCondition().Reason).To(Equal("Failed"))
	})

	It("keeps showing the drift when trying again after a later step failed", func() {
		markReady()
		markFailed("reading policy of kv-matrikkel-brukernavn from Altinn: responded 503")
		markDriftCorrected()
		registry.inAltinn = sameAsSpec()
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(driftCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("shows drift found when trying again after a check that failed", func() {
		markReady()
		markFailed("reading resource kv-matrikkel-brukernavn from Altinn: responded 503")
		markNoDrift()
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Endret i Altinn"
		registry.hasPolicy = true

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(recorder.Events).To(Receive(Equal("Warning ChangedInAltinn Overwrote changes made in Altinn to: title")))
		Expect(driftCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("saves drift found by a retry that fails again the same way", func() {
		policyCheckErr := errors.New("reading policy of kv-matrikkel-brukernavn from Altinn: responded 503")
		markReady()
		markFailed(policyCheckErr.Error())
		markNoDrift()
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Endret i Altinn"
		registry.policyCheckErr = policyCheckErr

		_, err := reconcile()

		Expect(err).To(HaveOccurred())
		Expect(driftCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("shows drift found when trying again after a check failed for a spec synced without DriftCorrected", func() {
		markReady()
		registry.getErr = errors.New("reading resource acme-example-api from Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(HaveOccurred())
		Expect(driftCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status": Equal(metav1.ConditionUnknown), "Reason": Equal("NotChecked"),
		})))

		registry.getErr = nil
		registry.inAltinn = sameAsSpec()
		registry.inAltinn.Title.Nb = "Endret i Altinn"
		registry.hasPolicy = true

		_, err = reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(recorder.Events).To(Receive(Equal("Warning ChangedInAltinn Overwrote changes made in Altinn to: title")))
		Expect(driftCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("leaves DriftCorrected as it was when the sync fails before writing", func() {
		markReady()
		markDriftCorrected()
		registry.getErr = errors.New("reading resource acme-example-api from Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(HaveOccurred())
		Expect(recorder.Events).NotTo(Receive())
		Expect(driftCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("sets the policy again when it was changed in Altinn after the resource was ready", func() {
		markReady()
		registry.inAltinn = sameAsSpec()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(BeEmpty())
		Expect(registry.updated).To(BeEmpty())
		Expect(registry.policies).To(Equal([]string{"acme-example-api"}))
		Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("sets the policy when it creates the resource again after it was ready", func() {
		markReady()

		_, err := reconcile()

		Expect(err).NotTo(HaveOccurred())
		Expect(registry.created).To(HaveLen(1))
		Expect(registry.policies).To(Equal([]string{"acme-example-api"}))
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
			registry.getErr = fmt.Errorf("resource acme-example-api is a MaskinportenSchema owned by 987654321: %w",
				altinn.ErrTaken)
		}, "Taken", "owned by 987654321"),
	)

	DescribeTable("reads Altinn only once when Altinn will never take the resource as it is",
		func(setUp func()) {
			resource.Annotations = map[string]string{"altinnator.kartverket.no/resync": "true"}
			setUp()
			_, err := reconcile()
			Expect(err).NotTo(HaveOccurred())
			Expect(registry.reads).To(Equal(1))

			// Like the event from removing the annotation, or a restart
			result, err := reconcile()

			Expect(err).NotTo(HaveOccurred())
			Expect(result.IsZero()).To(BeTrue())
			Expect(registry.reads).To(Equal(1))
		},
		Entry("when Altinn rejects it", func() {
			registry.createErr = fmt.Errorf("responded 400: %w", altinn.ErrRejected)
		}),
		Entry("when another resource has the id", func() {
			registry.getErr = fmt.Errorf("resource acme-example-api is owned by 987654321: %w", altinn.ErrTaken)
		}),
		Entry("when it is withdrawn in Altinn", func() {
			registry.inAltinn = sameAsSpec()
			registry.inAltinn.Status = "Withdrawn"
		}),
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
		registry.createErr = errors.New("creating resource acme-example-api in Altinn: responded 503")

		_, err := reconcile()

		Expect(err).To(MatchError(ContainSubstring("responded 503")))
		Expect(readyCondition()).To(PointTo(MatchFields(IgnoreExtras, Fields{
			"Status":  Equal(metav1.ConditionFalse),
			"Reason":  Equal("Failed"),
			"Message": ContainSubstring("responded 503"),
		})))
	})

	It("sets the policy on the next try when setting it failed after the resource was created", func() {
		registry.policyErr = errors.New("setting the policy of resource acme-example-api in Altinn: responded 503")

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
		Expect(registry.policies).To(Equal([]string{"acme-example-api", "acme-example-api"}))
		Expect(readyCondition().Status).To(Equal(metav1.ConditionTrue))
	})

	It("gets an event recorder from the manager when it has none", func() {
		scheme := runtime.NewScheme()
		Expect(altinnatorv1alpha1.AddToScheme(scheme)).To(Succeed())
		skipNameValidation := true
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:     scheme,
			Metrics:    metricsserver.Options{BindAddress: "0"},
			Controller: config.Controller{SkipNameValidation: &skipNameValidation},
		})
		Expect(err).NotTo(HaveOccurred())
		reconciler := &controller.MaskinportenSchemaResourceReconciler{Client: mgr.GetClient(), Registry: registry}

		Expect(reconciler.SetupWithManager(mgr)).To(Succeed())

		Expect(reconciler.Recorder).NotTo(BeNil())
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

var _ = Describe("MaskinportenSchemaResourceReconciler in the manager", func() {
	It("makes a new MaskinportenSchemaResource ready", func() {
		resource := &altinnatorv1alpha1.MaskinportenSchemaResource{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "example-api"},
			Spec: altinnatorv1alpha1.MaskinportenSchemaResourceSpec{
				ResourceID:            "acme-example-api",
				Scopes:                []string{"acme:example:read"},
				Title:                 altinnatorv1alpha1.MultilingualText{En: "Example API", Nb: "Eksempel-API", Nn: "Eksempel-API"},
				Description:           altinnatorv1alpha1.MultilingualText{En: "An API to test with", Nb: "Et API å teste med", Nn: "Eit API å teste med"},
				DelegationDescription: altinnatorv1alpha1.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
			},
		}
		Expect(k8sClient.Create(ctx, resource)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, resource)).To(Succeed()) })

		Eventually(func(g Gomega) {
			saved := new(altinnatorv1alpha1.MaskinportenSchemaResource)
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(resource), saved)).To(Succeed())
			g.Expect(meta.IsStatusConditionTrue(saved.Status.Conditions, "Ready")).To(BeTrue())
		}).WithTimeout(10 * time.Second).Should(Succeed())
	})
})
