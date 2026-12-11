package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"github.com/kartverket/altinnator/pkg/altinn"
	"github.com/kartverket/altinnator/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

const readyCondition = "Ready"

// Ready reasons for a resource Altinn will never take as it is
const (
	reasonRejected  = "Rejected"
	reasonTaken     = "Taken"
	reasonWithdrawn = "Withdrawn"
)

const withdrawFinalizer = "altinnator.kartverket.no/withdraw"

// Altinn's status for a resource that is not visible and cannot be delegated
const statusWithdrawn = "Withdrawn"

var errWithdrawn = errors.New("withdrawn in Altinn, so it cannot be delegated")

// Changes made directly in Altinn cause no event in the cluster. Each resource is looked at again
// every requeueInterval, and Altinn is read again once the last sync is older than staleSyncThreshold.
const (
	requeueInterval    = 8 * time.Hour
	staleSyncThreshold = 7 * 24 * time.Hour
)

// Lets a team have Altinn read again before the last sync is stale
const resyncAnnotation = "altinnator.kartverket.no/resync"

// registry is what the controller needs from Altinn's Resource Registry
type registry interface {
	GetMaskinportenSchema(ctx context.Context, id string) (*altinn.MaskinportenSchema, error)
	CreateMaskinportenSchema(ctx context.Context, id string, content altinn.MaskinportenSchemaContent) error
	UpdateMaskinportenSchema(ctx context.Context, id string, content altinn.MaskinportenSchemaContent) error
	// HasMaskinportenSchemaPolicy reports whether the policy in Altinn is the one every MaskinportenSchema gets
	HasMaskinportenSchemaPolicy(ctx context.Context, id string) (bool, error)
	SetMaskinportenSchemaPolicy(ctx context.Context, id string) error
	WithdrawMaskinportenSchema(ctx context.Context, id string) error
}

// MaskinportenSchemaResourceReconciler reconciles a MaskinportenSchemaResource object
type MaskinportenSchemaResourceReconciler struct {
	client.Client
	Registry registry
}

// SetupWithManager sets up the controller with the Manager.
func (r *MaskinportenSchemaResourceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(
			&altinnatorv1alpha1.MaskinportenSchemaResource{},
			builder.WithPredicates(predicate.Or(
				predicate.GenerationChangedPredicate{},
				predicate.AnnotationChangedPredicate{},
			)),
		).
		Complete(r)
}

// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources/finalizers,verbs=update
// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources/status,verbs=get;update;patch

// Reconcile makes the resource in Altinn match the MaskinportenSchemaResource, and shows how that went in its Ready
// condition.
func (r *MaskinportenSchemaResourceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rLog := log.GetLogger(ctx)

	resource := new(altinnatorv1alpha1.MaskinportenSchemaResource)
	if err := r.Get(ctx, req.NamespacedName, resource); err != nil {
		if apierrors.IsNotFound(err) {
			rLog.Debug("MaskinportenSchemaResource not found. Probably a delete.")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get MaskinportenSchemaResource: %w", err)
	}
	if !resource.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.withdraw(ctx, resource)
	}
	if upToDate(resource) {
		return ctrl.Result{RequeueAfter: requeueInterval}, nil
	}
	if refused(resource) {
		return ctrl.Result{}, nil
	}

	if err := r.setFinalizer(ctx, resource); err != nil {
		return ctrl.Result{}, err
	}

	syncErr := r.sync(ctx, resource)
	if err := r.report(ctx, resource, syncErr); err != nil {
		return ctrl.Result{}, err
	}
	// Left in place, the annotation could not be set again to have the resource looked at again
	if err := r.removeResyncAnnotation(ctx, resource); err != nil {
		return ctrl.Result{}, err
	}
	// Altinn will never take the resource as it is, and the status says why
	if syncErr != nil {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeueInterval}, nil
}

// upToDate says whether the resource in Altinn matched the spec recently enough that Altinn need not be read again
func upToDate(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	lastSync := resource.Status.SynchronizationTime
	_, resync := resource.Annotations[resyncAnnotation]
	return ready != nil && ready.Status == metav1.ConditionTrue && ready.ObservedGeneration == resource.Generation &&
		lastSync != nil && time.Since(lastSync.Time) < staleSyncThreshold && !resync
}

// refused says whether Altinn will never take the resource as it is, and neither a new spec nor the resync annotation
// asks to try again
func refused(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	_, resync := resource.Annotations[resyncAnnotation]
	return ready != nil && ready.ObservedGeneration == resource.Generation && !resync &&
		slices.Contains([]string{reasonRejected, reasonTaken, reasonWithdrawn}, ready.Reason)
}

func (r *MaskinportenSchemaResourceReconciler) removeResyncAnnotation(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	if _, ok := resource.Annotations[resyncAnnotation]; !ok {
		return nil
	}
	// Without the lock, removing the only annotation sends annotations: null, which would also remove any added
	// since the resource was read
	patch := client.MergeFromWithOptions(resource.DeepCopy(), client.MergeFromWithOptimisticLock{})
	delete(resource.Annotations, resyncAnnotation)
	if err := r.Patch(ctx, resource, patch); err != nil {
		return fmt.Errorf("failed to remove the %s annotation: %w", resyncAnnotation, err)
	}
	return nil
}

// setFinalizer makes sure the finalizer is there exactly when deleting the MaskinportenSchemaResource is to withdraw
// the resource in Altinn, so that it is in place before anything is written to Altinn.
func (r *MaskinportenSchemaResourceReconciler) setFinalizer(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		if !controllerutil.AddFinalizer(resource, withdrawFinalizer) {
			return nil
		}
	} else if !controllerutil.RemoveFinalizer(resource, withdrawFinalizer) {
		return nil
	}
	if err := r.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to set finalizer: %w", err)
	}
	return nil
}

// withdraw withdraws the resource in Altinn when the deletionPolicy says so, since Altinn does not allow deleting it,
// and then lets the MaskinportenSchemaResource go. It keeps the finalizer when withdrawing fails, and returns an error
// only when trying again may help.
func (r *MaskinportenSchemaResourceReconciler) withdraw(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	if !controllerutil.ContainsFinalizer(resource, withdrawFinalizer) {
		return nil
	}
	// The deletionPolicy may have changed to Retain after the deletion started, for instance while Altinn was down
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		err := r.Registry.WithdrawMaskinportenSchema(ctx, resource.Spec.ResourceID)
		// There is nothing of ours to withdraw, and keeping the finalizer would stop the MaskinportenSchemaResource
		// from ever being deleted
		if errors.Is(err, altinn.ErrNotFound) || errors.Is(err, altinn.ErrTaken) {
			err = nil
		}
		if err != nil {
			err = fmt.Errorf("failed to withdraw resource %s in Altinn: %w", resource.Spec.ResourceID, err)
			meta.SetStatusCondition(&resource.Status.Conditions, metav1.Condition{
				Type:               readyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             "WithdrawFailed",
				Message:            err.Error(),
				ObservedGeneration: resource.Generation,
			})
			updateErr := r.Status().Update(ctx, resource)
			// Altinn rejects the same withdrawal every time. A new spec, such as deletionPolicy Retain, tries again.
			if errors.Is(err, altinn.ErrRejected) {
				return updateErr
			}
			return errors.Join(err, updateErr)
		}
	}
	controllerutil.RemoveFinalizer(resource, withdrawFinalizer)
	if err := r.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to remove finalizer: %w", err)
	}
	return nil
}

func (r *MaskinportenSchemaResourceReconciler) sync(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	id := resource.Spec.ResourceID
	want := contentFrom(resource.Spec)
	have, err := r.Registry.GetMaskinportenSchema(ctx, id)
	switch {
	case err == nil && have.Status == statusWithdrawn:
		return fmt.Errorf("resource %s: %w", id, errWithdrawn)
	case errors.Is(err, altinn.ErrNotFound):
		err = r.Registry.CreateMaskinportenSchema(ctx, id, want)
	case err == nil && differs(want, have):
		err = r.Registry.UpdateMaskinportenSchema(ctx, id, want)
	}
	if err != nil {
		return err
	}
	// Altinn logs every policy written as a change, so it is only written when it differs
	hasPolicy, err := r.Registry.HasMaskinportenSchemaPolicy(ctx, id)
	if err != nil || hasPolicy {
		return err
	}
	return r.Registry.SetMaskinportenSchemaPolicy(ctx, id)
}

// report returns err only when trying again may help
func (r *MaskinportenSchemaResourceReconciler) report(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
	err error,
) error {
	ready := metav1.Condition{
		Type:               readyCondition,
		Status:             metav1.ConditionTrue,
		Reason:             "Synced",
		Message:            "The resource in Altinn matches the spec",
		ObservedGeneration: resource.Generation,
	}
	synced := err == nil
	switch {
	case errors.Is(err, altinn.ErrRejected):
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonRejected, err.Error()
		err = nil
	case errors.Is(err, altinn.ErrTaken):
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonTaken, err.Error()
		err = nil
	case errors.Is(err, errWithdrawn):
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonWithdrawn, err.Error()
		err = nil
	case err != nil:
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, "Failed", err.Error()
	}
	if synced {
		now := metav1.Now()
		resource.Status.SynchronizationTime = &now
	}
	if !meta.SetStatusCondition(&resource.Status.Conditions, ready) && !synced {
		return err
	}
	return errors.Join(err, r.Status().Update(ctx, resource))
}

func contentFrom(spec altinnatorv1alpha1.MaskinportenSchemaResourceSpec) altinn.MaskinportenSchemaContent {
	content := altinn.MaskinportenSchemaContent{
		Scopes:                spec.Scopes,
		Title:                 altinn.MultilingualText(spec.Title),
		Description:           altinn.MultilingualText(spec.Description),
		DelegationDescription: altinn.MultilingualText(spec.DelegationDescription),
		Homepage:              string(spec.Homepage),
	}
	for _, point := range spec.ContactPoints {
		content.ContactPoints = append(content.ContactPoints, altinn.ContactPoint{
			Category:    point.Category,
			Email:       string(point.Email),
			Telephone:   string(point.Telephone),
			ContactPage: string(point.ContactPage),
		})
	}
	for _, keyword := range spec.Keywords {
		content.Keywords = append(content.Keywords, altinn.Keyword(keyword))
	}
	return content
}

// slices.Equal counts a missing list and an empty one as the same, so an empty list from Altinn is no change
func differs(want altinn.MaskinportenSchemaContent, have *altinn.MaskinportenSchema) bool {
	return !slices.Equal(want.Scopes, have.Scopes) ||
		want.Title != have.Title ||
		want.Description != have.Description ||
		want.DelegationDescription != have.DelegationDescription ||
		want.Homepage != have.Homepage ||
		!slices.Equal(want.ContactPoints, have.ContactPoints) ||
		!slices.Equal(want.Keywords, have.Keywords)
}
