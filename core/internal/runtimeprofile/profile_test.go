package runtimeprofile

import (
	"testing"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

func TestBudgetsEnforcePlatformInvariantsWithoutForkingMargins(t *testing.T) {
	gw := Gateway()
	dt := Desktop()
	mob := MobileExtension()

	if gw.SoftHeapLimitBytes != 32<<20 {
		t.Fatalf("gateway heap limit = %d, want 32 MiB", gw.SoftHeapLimitBytes)
	}
	if dt.SoftHeapLimitBytes <= gw.SoftHeapLimitBytes {
		t.Fatalf("desktop heap limit (%d) should exceed gateway (%d)", dt.SoftHeapLimitBytes, gw.SoftHeapLimitBytes)
	}
	if mob.SoftHeapLimitBytes >= 25<<20 || !mob.EmbeddedSingleProcess || mob.EnableExternalUI || !mob.PreferFakeIPDNS {
		t.Fatalf("mobile extension budget violates 50 MB Jetsam safety invariants: %+v", mob)
	}

	raw := policy.Selection{
		RegionSwitchMarginMS:        180,
		LeafSwitchMarginMS:          120,
		MaxProbeCandidatesPerUnit:   12,
		MaxProbeConcurrency:         16,
		PerProviderProbeConcurrency: 4,
		ProbeSlotCount:              4,
		UnknownGraceRounds:          2,
	}

	clampedMob := mob.ClampSelection(raw)
	if clampedMob.RegionSwitchMarginMS != 180 || clampedMob.LeafSwitchMarginMS != 120 || clampedMob.UnknownGraceRounds != 2 {
		t.Fatalf("ClampSelection altered routing stability margins: %+v", clampedMob)
	}
	if clampedMob.ProbeSlotCount != 1 || clampedMob.MaxProbeConcurrency != 3 || clampedMob.PerProviderProbeConcurrency != 1 || clampedMob.MaxProbeCandidatesPerUnit != 4 {
		t.Fatalf("mobile ClampSelection did not cap concurrency/slots: %+v", clampedMob)
	}

	clampedDT := dt.ClampSelection(raw)
	if clampedDT.ProbeSlotCount != 4 || clampedDT.MaxProbeConcurrency != 8 || clampedDT.PerProviderProbeConcurrency != 2 || clampedDT.MaxProbeCandidatesPerUnit != 8 {
		t.Fatalf("desktop ClampSelection unexpected caps: %+v", clampedDT)
	}
}

func TestForKindDefaultsToGateway(t *testing.T) {
	if got := ForKind("unknown"); got.Kind != KindGateway {
		t.Fatalf("ForKind(unknown) = %q, want %q", got.Kind, KindGateway)
	}
	if got := ForKind(KindDesktop); got.Kind != KindDesktop {
		t.Fatalf("ForKind(desktop) = %q", got.Kind)
	}
	if got := ForKind(KindMobileExtension); got.Kind != KindMobileExtension {
		t.Fatalf("ForKind(mobile_extension) = %q", got.Kind)
	}
}
