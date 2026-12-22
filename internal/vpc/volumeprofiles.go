package vpc

import (
	"context"
	"slices"

	"github.com/IBM/vpc-go-sdk/vpcv1"
)

// VolumeLimits are the capacity limits, in GB, that the VPC API gives one block storage volume profile for a boot
// volume and for a data volume. A limit the API does not give is 0.
type VolumeLimits struct {
	Name                 string
	BootMinGB, BootMaxGB int
	DataMinGB, DataMaxGB int
}

// VolumeProfileLister reads the volume profiles the account can use in the region.
type VolumeProfileLister interface {
	VolumeProfiles(ctx context.Context) ([]VolumeLimits, error)
}

// capacityRange is the smallest and largest value of a profile's capacity field, whether the API gives it as a fixed
// value, a list of values or a range.
func capacityRange(value, min, max *int64, values []int64) (lo, hi int) {
	if value != nil {
		return int(*value), int(*value)
	}
	if len(values) > 0 {
		return int(slices.Min(values)), int(slices.Max(values))
	}
	return int64Val(min, nil), int64Val(max, nil)
}

// VolumeProfiles lists the volume profiles the account can use in the region, with the boot and data capacity limits
// of each. A profile the account has no access to, such as sdp without the allowlist, is not in the list.
func (c *SDKClient) VolumeProfiles(ctx context.Context) ([]VolumeLimits, error) {
	var out []VolumeLimits
	var start *string
	for {
		page, resp, err := c.api.ListVolumeProfilesWithContext(ctx, &vpcv1.ListVolumeProfilesOptions{Start: start})
		if err != nil {
			return nil, apiErr("list volume profiles", err, resp)
		}
		for _, p := range page.Profiles {
			v := VolumeLimits{Name: deref(p.Name)}
			if b, ok := p.BootCapacity.(*vpcv1.VolumeProfileBootCapacity); ok {
				v.BootMinGB, v.BootMaxGB = capacityRange(b.Value, b.Min, b.Max, b.Values)
			}
			if d, ok := p.Capacity.(*vpcv1.VolumeProfileCapacity); ok {
				v.DataMinGB, v.DataMaxGB = capacityRange(d.Value, d.Min, d.Max, d.Values)
			}
			out = append(out, v)
		}
		if page.Next == nil {
			return out, nil
		}
		start = nextStart(page.Next.Href)
	}
}
