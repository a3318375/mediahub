package organize

import (
	"context"
	"errors"

	"testing"
)

var errTriggerPreview = errors.New("shared preview reached")

type triggerRepository struct {
	drives Drives
	cron   string
}

func (r triggerRepository) OrganizeSchedule() (Schedule, error) {
	return Schedule{Drives: r.drives, Cron: r.cron}, nil
}

func (triggerRepository) ReadSecret(string, string) (string, error) { return "", nil }
func (triggerRepository) OrganizeRules() ([]Rule, error) {
	return []Rule{{ID: "global", Simple: true}, {ID: "quark", Simple: true, AccountID: "quark:test", TargetID: "target"}}, nil
}
func (triggerRepository) OrganizeRule(string) (Rule, error)                         { return Rule{}, errTriggerPreview }
func (triggerRepository) OrganizePlans(bool) ([]Plan, error)                        { return nil, nil }
func (triggerRepository) OrganizePlan(string) (Plan, error)                         { return Plan{}, nil }
func (triggerRepository) CreateOrganizePlan(p Plan) (Plan, error)                   { return p, nil }
func (triggerRepository) SaveOrganizePlan(Plan) error                               { return nil }
func (triggerRepository) OrganizeRan(string, string) (bool, error)                  { return false, nil }
func (triggerRepository) QuarkSavedItems(string, string) ([]TransferReceipt, error) { return nil, nil }
func (triggerRepository) OrganizeLookup(string) Lookup                              { return nil }
func (triggerRepository) InterruptedInstalls(string) ([]Plan, error)                { return nil, nil }

func TestProcessingTriggerReusesSchedulerWithoutEnablingCron(t *testing.T) {
	s := &Service{Store: triggerRepository{}}
	if err := s.Tick(context.Background()); err != nil {
		t.Fatalf("disabled cron ran: %v", err)
	}
	if err := s.tick(context.Background(), true); !errors.Is(err, errTriggerPreview) {
		t.Fatalf("manual run did not reach the shared preview: %v", err)
	}
	for i := 0; i < 10; i++ {
		s.Trigger()
	}
	if len(s.wakeChannel()) != 1 {
		t.Fatal("repeated triggers were not coalesced")
	}
}

func TestUnselectedOrganizeDriveIsNotTriggered(t *testing.T) {
	for _, tc := range []struct {
		quark  bool
		drives Drives
	}{{false, Drives{"quark"}}, {true, Drives{"115"}}, {false, Drives{}}} {
		s := &Service{Store: triggerRepository{drives: tc.drives}, Quark: tc.quark}
		if err := s.tick(context.Background(), true); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedScheduleAppliesToBothSimpleRules(t *testing.T) {
	for _, isQuark := range []bool{false, true} {
		s := &Service{Store: triggerRepository{cron: "* * * * *"}, Quark: isQuark}
		if err := s.Tick(context.Background()); !errors.Is(err, errTriggerPreview) {
			t.Fatalf("quark=%v schedule: %v", isQuark, err)
		}
	}
}
