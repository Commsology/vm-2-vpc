package moves

import (
	"context"
	"net"
	"net/netip"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

// checkWorkerSSH refuses a plan whose worker would not accept SSH from this server, which is how v2vd drives the
// worker: without an inbound rule for tcp port 22 from the control VSI the move waits at the worker step and fails. A
// worker with no security group joins its VPC's default group, which is checked instead. When the rules cannot settle
// it (a rule names another group as its source, or they cannot be read) the plan gets a warning that names the rule.
// A VPC client that cannot read rules is not checked.
func (d Deps) checkWorkerSSH(ctx context.Context, p plan.Plan) ([]help.Message, error) {
	cloud, err := d.vpcClient(p.Target.Region)
	if err != nil {
		return nil, nil
	}
	checker, ok := cloud.(vpc.SSHChecker)
	if !ok {
		return nil, nil
	}
	var from, source string
	workersAt := d.workerSubnetOf(p)
	if addrs, err := cloud.SubnetAddresses(ctx, p.Target.VPC, workersAt); err == nil {
		from = d.controlAddr(addrs.CIDR)
	}
	source = "the control VSI"
	if from != "" {
		source = from
	}
	what := "the VPC's default security group"
	if g := p.Worker.SecurityGroups; len(g) > 0 {
		what = "the worker's security group " + strings.Join(g, " and ")
	}
	admit, err := checker.SSHAdmitted(ctx, p.Target.VPC, p.Worker.SecurityGroups, from)
	switch {
	case err != nil:
		return []help.Message{help.New("worker-ssh-unconfirmed", what, source, err.Error(), what, source)}, nil
	case admit == vpc.AdmitNo:
		return nil, help.Refusals{help.New("worker-ssh-refused", what, source, source, what)}
	case admit == vpc.AdmitUnknown:
		return []help.Message{help.New("worker-ssh-unconfirmed", what, source, "a rule names another security group as its source, or the address is not known", what, source)}, nil
	}
	return nil, nil
}

func (d Deps) controlAddr(cidr string) string {
	if d.ControlAddr != nil {
		return d.ControlAddr(cidr)
	}
	return outboundAddr(cidr)
}

// outboundAddr is the address this server would use to reach a range: the operating system's choice for the first
// address of the range. A UDP "connection" sends nothing; it only picks the route.
func outboundAddr(cidr string) string {
	pfx, err := netip.ParsePrefix(cidr)
	if err != nil {
		return ""
	}
	to := pfx.Masked().Addr().Next()
	c, err := net.Dial("udp", net.JoinHostPort(to.String(), "9"))
	if err != nil {
		return ""
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsUnspecified() {
		return a.IP.String()
	}
	return ""
}

// workerSubnetOf is the name of the subnet the plan's worker goes in: the plan's own worker subnet, else the install's
// V2V_WORKER_SUBNET, else the target's subnet.
func (d Deps) workerSubnetOf(p plan.Plan) string {
	if sn := strings.TrimSpace(p.Worker.Subnet); sn != "" {
		return sn
	}
	if sn := strings.TrimSpace(d.Getenv(WorkerSubnetSetting)); sn != "" {
		return sn
	}
	return p.Target.Subnet
}

// checkWorkerZone refuses a plan whose worker subnet is in another zone than the target's. VPC refuses a worker in a
// different zone from the server it is built for, and only at the order step, after the plan was accepted (#748). The
// target's own subnet is never checked, and a worker subnet that cannot be found in the target's VPC, or has no zone,
// is left to the order step.
func (d Deps) checkWorkerZone(ctx context.Context, p plan.Plan) error {
	named, source := strings.TrimSpace(p.Worker.Subnet), "the plan's worker.subnet"
	if named == "" {
		named, source = strings.TrimSpace(d.Getenv(WorkerSubnetSetting)), WorkerSubnetSetting
	}
	if named == "" || p.Target.Zone == "" {
		return nil
	}
	cloud, err := d.vpcClient(p.Target.Region)
	if err != nil {
		return nil
	}
	all, err := cloud.RegionSubnets(ctx)
	if err != nil {
		return nil
	}
	var zone string
	for _, byName := range []bool{true, false} {
		for _, s := range all {
			if (p.Target.VPC != "" && s.VPC != p.Target.VPC) || (byName && s.Name != named) || (!byName && s.ID != named) {
				continue
			}
			zone = s.Zone
		}
		if zone != "" {
			break
		}
	}
	if zone == "" || zone == p.Target.Zone {
		return nil
	}
	return help.Refusals{help.New("worker-subnet-zone-differs", named, zone, source, p.Target.Zone, p.Target.Zone, p.Target.Zone)}
}
