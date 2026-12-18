package maskinportenschemaresource

import (
	"context"
	"errors"
	"fmt"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"github.com/kartverket/altinnator/pkg/log"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// +kubebuilder:webhook:path=/validate-altinnator-kartverket-no-v1alpha1-maskinportenschemaresource,mutating=false,failurePolicy=fail,sideEffects=None,groups=altinnator.kartverket.no,resources=maskinportenschemaresources,verbs=create,versions=v1alpha1,name=vmaskinportenschemaresource-v1alpha1.kb.io,admissionReviewVersions=v1
// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources,verbs=list

type Validator struct {
	reader client.Reader
}

var _ admission.Validator[*altinnatorv1alpha1.MaskinportenSchemaResource] = &Validator{}

// The API reader skips the cache, which could miss a resource created moments ago
func SetupWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &altinnatorv1alpha1.MaskinportenSchemaResource{}).
		WithValidator(&Validator{reader: mgr.GetAPIReader()}).
		Complete()
}

func (v *Validator) ValidateCreate(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) (admission.Warnings, error) {
	logger := log.GetLogger(ctx)
	var resources altinnatorv1alpha1.MaskinportenSchemaResourceList
	if err := v.reader.List(ctx, &resources); err != nil {
		logger.Error(err, "failed to list MaskinportenSchemaResources")
		return nil, errors.New("could not check whether the resourceId is already used, try again")
	}
	for _, other := range resources.Items {
		if other.Spec.ResourceID == resource.Spec.ResourceID {
			logger.Info("Refused a MaskinportenSchemaResource whose resourceId is already used",
				"generateName", resource.GenerateName, "resourceId", resource.Spec.ResourceID,
				"usedByNamespace", other.Namespace, "usedByName", other.Name)
			return nil, fmt.Errorf("resourceId %s is already used", resource.Spec.ResourceID)
		}
	}
	return nil, nil
}

// admission.Validator needs all three, but the webhook only runs on create: the CRD keeps resourceId from changing, and
// a delete frees the id
func (v *Validator) ValidateUpdate(
	_ context.Context,
	_, _ *altinnatorv1alpha1.MaskinportenSchemaResource,
) (admission.Warnings, error) {
	return nil, nil
}

func (v *Validator) ValidateDelete(
	_ context.Context,
	_ *altinnatorv1alpha1.MaskinportenSchemaResource,
) (admission.Warnings, error) {
	return nil, nil
}
