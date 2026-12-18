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

// Ready reason for a withdrawal Altinn will never take until the spec changes
const reasonWithdrawRejected = "WithdrawRejected"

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
	WithdrawMaskinportenSchema(ctx context.Context, id string) (bool, error)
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
	resource := new(altinnatorv1alpha1.MaskinportenSchemaResource)
	if err := r.Get(ctx, req.NamespacedName, resource); err != nil {
		if apierrors.IsNotFound(err) {
			rLog := log.GetLogger(ctx)
			rLog.Debug("MaskinportenSchemaResource is gone, so there is nothing to do")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get MaskinportenSchemaResource: %w", err)
	}
	ctx = ctrl.LoggerInto(ctx, ctrl.LoggerFrom(ctx).WithValues(
		"resourceId", resource.Spec.ResourceID, "generation", resource.Generation,
	))
	rLog := log.GetLogger(ctx)

	if !resource.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.withdraw(ctx, resource)
	}
	if upToDate(resource) {
		rLog.Debug("Skipping, since the resource in Altinn matched the spec at the last sync",
			"lastSync", resource.Status.SynchronizationTime.Time, "requeueAfter", requeueInterval.String())
		return ctrl.Result{RequeueAfter: requeueInterval}, nil
	}
	if refused(resource) {
		rLog.Debug("Skipping, since Altinn refused the resource as it is. Change the spec or add the resync "+
			"annotation to try again", "reason", readyReason(resource))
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
		rLog.Info("Altinn refused the resource as it is, so it is not tried again. Change the spec or add the "+
			"resync annotation to try again", "reason", readyReason(resource), "error", syncErr.Error())
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeueInterval}, nil
}

// upToDate says whether the resource in Altinn matched the spec recently enough that Altinn need not be read again
func upToDate(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	lastSync := resource.Status.SynchronizationTime
	_, resync := resource.Annotations[resyncAnnotation]
	return lastSyncSucceeded(resource) &&
		lastSync != nil && time.Since(lastSync.Time) < staleSyncThreshold && !resync
}

// readyReason is the reason of the Ready condition, or "" when there is none
func readyReason(resource *altinnatorv1alpha1.MaskinportenSchemaResource) string {
	if ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition); ready != nil {
		return ready.Reason
	}
	return ""
}

// lastSyncSucceeded says whether the last sync of this spec succeeded
func lastSyncSucceeded(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	return ready != nil && ready.Status == metav1.ConditionTrue && ready.ObservedGeneration == resource.Generation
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
	rLog := log.GetLogger(ctx)
	rLog.Debug("Removed the resync annotation")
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
	rLog := log.GetLogger(ctx)
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		rLog.Debug("Added the withdraw finalizer, since the deletionPolicy is Withdraw")
	} else {
		rLog.Debug("Removed the withdraw finalizer, since the deletionPolicy is Retain")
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
	rLog := log.GetLogger(ctx)
	if !controllerutil.ContainsFinalizer(resource, withdrawFinalizer) {
		rLog.Debug("Being deleted without the withdraw finalizer, so the resource is left in Altinn")
		return nil
	}
	// The deletionPolicy may have changed to Retain after the deletion started, for instance while Altinn was down
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		// Without this, a restart would send Altinn the withdrawal it already rejected
		if withdrawalRejected(resource) {
			rLog.Debug("Not withdrawing again, since Altinn rejected the withdrawal and the spec has not changed")
			return nil
		}
		wrote, err := r.Registry.WithdrawMaskinportenSchema(ctx, resource.Spec.ResourceID)
		switch {
		case err == nil && wrote:
			rLog.Info("Withdrew the resource in Altinn")
		case err == nil:
			rLog.Debug("The resource is already withdrawn in Altinn, so nothing is written")
		// There is nothing of ours to withdraw, and keeping the finalizer would stop the MaskinportenSchemaResource
		// from ever being deleted
		case errors.Is(err, altinn.ErrNotFound) || errors.Is(err, altinn.ErrTaken):
			rLog.Debug("There is nothing of ours to withdraw in Altinn", "error", err.Error())
			err = nil
		}
		if err != nil {
			err = fmt.Errorf("failed to withdraw resource %s in Altinn: %w", resource.Spec.ResourceID, err)
			rejected := errors.Is(err, altinn.ErrRejected)
			reason := "WithdrawFailed"
			if rejected {
				reason = reasonWithdrawRejected
			}
			meta.SetStatusCondition(&resource.Status.Conditions, metav1.Condition{
				Type:               readyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             reason,
				Message:            err.Error(),
				ObservedGeneration: resource.Generation,
			})
			updateErr := r.Status().Update(ctx, resource)
			// Altinn rejects the same withdrawal every time. A new spec, such as deletionPolicy Retain, tries again.
			if rejected {
				if updateErr == nil {
					rLog.Info("Altinn rejected the withdrawal, so it is not tried again. Change the spec to try again, "+
						"or set deletionPolicy Retain to let the MaskinportenSchemaResource go", "error", err.Error())
				}
				return updateErr
			}
			return errors.Join(err, updateErr)
		}
	} else {
		rLog.Debug("The deletionPolicy is no longer Withdraw, so the resource is left in Altinn")
	}
	controllerutil.RemoveFinalizer(resource, withdrawFinalizer)
	if err := r.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to remove finalizer: %w", err)
	}
	rLog.Debug("Removed the withdraw finalizer, so the MaskinportenSchemaResource can go")
	return nil
}

// withdrawalRejected says whether Altinn rejected withdrawing the resource as the spec is now
func withdrawalRejected(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	return ready != nil && ready.ObservedGeneration == resource.Generation && ready.Reason == reasonWithdrawRejected
}

func (r *MaskinportenSchemaResourceReconciler) sync(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	rLog := log.GetLogger(ctx)
	id := resource.Spec.ResourceID
	want := contentFrom(resource.Spec)
	wasSynced := lastSyncSucceeded(resource)
	have, err := r.Registry.GetMaskinportenSchema(ctx, id)
	switch {
	case err == nil && have.Status == statusWithdrawn:
		return fmt.Errorf("resource %s: %w", id, errWithdrawn)
	case errors.Is(err, altinn.ErrNotFound):
		if err = r.Registry.CreateMaskinportenSchema(ctx, id, want); err == nil {
			rLog.Info("Created the resource in Altinn", "lastSyncSucceeded", wasSynced)
		}
	case err == nil:
		fields := differences(want, have)
		if len(fields) == 0 {
			rLog.Debug("The resource in Altinn matches the spec")
			break
		}
		if err = r.Registry.UpdateMaskinportenSchema(ctx, id, want); err == nil {
			rLog.Info("Updated the resource in Altinn", "fields", fields, "lastSyncSucceeded", wasSynced)
		}
	}
	if err != nil {
		return err
	}
	// Altinn logs every policy written as a change, so it is only written when it differs
	hasPolicy, err := r.Registry.HasMaskinportenSchemaPolicy(ctx, id)
	if err != nil {
		return err
	}
	if hasPolicy {
		rLog.Debug("The policy in Altinn is the one every MaskinportenSchema gets")
		return nil
	}
	if err := r.Registry.SetMaskinportenSchemaPolicy(ctx, id); err != nil {
		return err
	}
	rLog.Info("Set the policy in Altinn", "lastSyncSucceeded", wasSynced)
	return nil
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

// differences names the fields of the spec that differ in Altinn. slices.Equal counts a missing list and an empty one
// as the same, so an empty list from Altinn is no change.
func differences(want altinn.MaskinportenSchemaContent, have *altinn.MaskinportenSchema) []string {
	var fields []string
	for _, field := range []struct {
		name   string
		differ bool
	}{
		{"scopes", !slices.Equal(want.Scopes, have.Scopes)},
		{"title", want.Title != have.Title},
		{"description", want.Description != have.Description},
		{"delegationDescription", want.DelegationDescription != have.DelegationDescription},
		{"homepage", want.Homepage != have.Homepage},
		{"contactPoints", !slices.Equal(want.ContactPoints, have.ContactPoints)},
		{"keywords", !slices.Equal(want.Keywords, have.Keywords)},
	} {
		if field.differ {
			fields = append(fields, field.name)
		}
	}
	return fields
}
