package siem

import (
	"fmt"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/config"
)

// Classes of OCSF, whose first digit is their category: https://schema.ocsf.io/1.4.0
const (
	ocsfVersion = "1.4.0"

	detectionFinding = 2004
	authentication   = 3002
	entityManagement = 3004
)

const (
	other = 99

	informational = 1
	low           = 2
	medium        = 3
	critical      = 5

	statusSuccess, statusFailure = 1, 2
	findingNew, findingResolved  = 1, 4
	openID                       = 4
	unknownUser                  = "unknown"
)

type named struct {
	Name string `json:"name,omitempty"`
	UID  string `json:"uid,omitempty"`
	Type string `json:"type,omitempty"`
}

type address struct {
	IP string `json:"ip"`
}

type product struct {
	Name    string `json:"name"`
	Vendor  string `json:"vendor_name"`
	Version string `json:"version"`
}

type metadata struct {
	Version string  `json:"version"`
	Product product `json:"product"`
	// UID is the same when an event is sent twice.
	UID  string `json:"uid,omitempty"`
	Code string `json:"event_code"`
}

type actor struct {
	User named `json:"user"`
}

type findingInfo struct {
	UID     string   `json:"uid"`
	Title   string   `json:"title"`
	Types   []string `json:"types"`
	Created int64    `json:"created_time"`
}

// event is one event of OCSF. The fields without value are left out.
type event struct {
	Category     int          `json:"category_uid"`
	Class        int          `json:"class_uid"`
	Activity     int          `json:"activity_id"`
	Type         int          `json:"type_uid"`
	Time         int64        `json:"time"`
	Severity     int          `json:"severity_id"`
	Status       int          `json:"status_id"`
	StatusDetail string       `json:"status_detail,omitempty"`
	Alert        bool         `json:"is_alert,omitempty"`
	Metadata     metadata     `json:"metadata"`
	User         *named       `json:"user,omitempty"`
	Protocol     int          `json:"auth_protocol_id,omitempty"`
	ProtocolName string       `json:"auth_protocol,omitempty"`
	Source       *address     `json:"src_endpoint,omitempty"`
	Service      *named       `json:"service,omitempty"`
	Actor        *actor       `json:"actor,omitempty"`
	Entity       *named       `json:"entity,omitempty"`
	Finding      *findingInfo `json:"finding_info,omitempty"`
	// Unmapped is what OCSF has no field for.
	Unmapped map[string]string `json:"unmapped,omitempty"`
}

func newEvent(class, activity int, at time.Time, code, uid string) event {
	return event{
		Category: class / 1000, Class: class, Activity: activity, Type: class*100 + activity,
		Time: at.UnixMilli(), Severity: informational, Status: statusSuccess,
		Metadata: metadata{ocsfVersion, product{"Soaig", "Soaig", internal.Version}, uid, code},
	}
}

// ofSignIn describes a sign in. The reason is empty when it succeeded.
func ofSignIn(in store.SignIn, reason string) event {
	const logon = 1
	e := newEvent(authentication, logon, in.At, "sign_in", "")
	if in.ID != 0 {
		e.Metadata.UID = fmt.Sprintf("sign-in-%d", in.ID)
	}
	e.User, e.Source, e.Service = &named{Name: in.User}, &address{in.Client}, &named{Name: "Soaig portal"}
	e.Protocol, e.ProtocolName = other, in.Method
	if in.Method == "oidc" {
		e.Protocol = openID
	}
	if reason != "" {
		e.Severity, e.Status, e.StatusDetail = low, statusFailure, reason
	}
	if in.User == "" {
		e.User.Name = unknownUser
	}
	return e
}

// ofChange describes an entry of the audit log: who changed what, and not how.
func ofChange(entry store.AuditEntry) event {
	activity, known := map[config.Action]int{config.ActionCreate: 1, config.ActionUpdate: 3, config.ActionDelete: 4}[entry.Action]
	if !known {
		activity = other
	}
	e := newEvent(entityManagement, activity, entry.At, "change", fmt.Sprintf("audit-%d", entry.ID))
	e.Actor = &actor{named{Name: entry.Author}}
	e.Entity = &named{Name: entry.Name, Type: string(entry.Kind)}
	if entry.Workspace != nil {
		e.Unmapped = map[string]string{"workspace": *entry.Workspace}
	}
	return e
}

// ofProblem describes the opening or the end of a problem.
func ofProblem(change store.ProblemChange) event {
	const opened, closed = 1, 3
	activity, status := opened, findingNew
	if change.Closed {
		activity, status = closed, findingResolved
	}
	uid := fmt.Sprintf("problem-%d", change.ID)
	e := newEvent(detectionFinding, activity, change.At, "problem", fmt.Sprintf("%s-%d", uid, change.Sequence))
	e.Severity = map[string]int{"critical": critical, "warning": medium}[change.Severity]
	if e.Severity == 0 {
		e.Severity = informational
	}
	e.Status, e.Alert = status, !change.Closed && e.Severity > informational
	e.Finding = &findingInfo{UID: uid, Title: change.Message, Types: []string{change.Kind}, Created: change.FirstSeenAt.UnixMilli()}
	e.Unmapped = map[string]string{}
	for name, value := range map[string]string{"workspace": change.Workspace, "cluster": change.Cluster, "object": change.Object} {
		if value != "" {
			e.Unmapped[name] = value
		}
	}
	return e
}

func ofForwarded(f store.Forwarded) []event {
	events := make([]event, 0, len(f.Audit)+len(f.Problems)+len(f.SignIns))
	for _, in := range f.SignIns {
		events = append(events, ofSignIn(in, ""))
	}
	for _, entry := range f.Audit {
		events = append(events, ofChange(entry))
	}
	for _, change := range f.Problems {
		events = append(events, ofProblem(change))
	}
	return events
}
