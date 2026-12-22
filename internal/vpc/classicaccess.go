package vpc

import (
	"context"

	"github.com/IBM/vpc-go-sdk/vpcv1"
)

// ClassicAccessReader is a VPC client that can say whether a VPC has Classic access. A plan that keeps a Classic server's
// private address is refused for such a VPC (issue #709).
type ClassicAccessReader interface {
	ClassicAccess(ctx context.Context, vpcName string) (bool, error)
}

var _ ClassicAccessReader = (*SDKClient)(nil)

// ClassicAccess reads the classic_access flag of the VPC named, or with the id, vpcName.
func (c *SDKClient) ClassicAccess(ctx context.Context, vpcName string) (bool, error) {
	id, err := c.vpcID(ctx, vpcName)
	if err != nil {
		return false, err
	}
	v, resp, err := c.api.GetVPCWithContext(ctx, &vpcv1.GetVPCOptions{ID: &id})
	if err != nil {
		return false, apiErr("get VPC", err, resp)
	}
	return v.ClassicAccess != nil && *v.ClassicAccess, nil
}
