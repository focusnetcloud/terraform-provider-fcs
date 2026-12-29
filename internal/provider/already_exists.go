package provider

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
)

// addAlreadyExistsError handles a create that hit an existing resource. It must
// not reach state: `terraform destroy` would delete something this
// configuration did not create. {id} in next is replaced by the resource ID.
// A resource still being torn down (replacement under the same name) must not
// be imported, so next is dropped for it.
func addAlreadyExistsError(diags *diag.Diagnostics, typeName, next string, err error) bool {
	var exists *client.AlreadyExistsError
	if !errors.As(err, &exists) {
		return false
	}
	title := typeName + " already exists"
	if exists.Status == "offboarding" || exists.Status == "destroying" {
		title = typeName + " is still being deleted"
		next = "The previous one (ID {id}) is still being deleted. Run `terraform apply` again once it is gone."
	}
	diags.AddError(title,
		fmt.Sprintf("This %s already exists (ID %s) and was not changed. %s",
			typeName, exists.ID, strings.ReplaceAll(next, "{id}", exists.ID)),
	)
	return true
}
