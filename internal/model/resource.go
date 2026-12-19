// Package model defines the provider-agnostic types every cloud provider
// implementation maps its resources into, so the TUI never needs to know
// about AWS/GCP/Azure specifics.
package model

import "time"

// Category groups resources for display (tabs in the TUI, sidebar counts).
type Category string

const (
	CategoryNetwork     Category = "Networking"
	CategoryEC2         Category = "EC2"
	CategoryLambda      Category = "Lambda"
	CategoryContainers  Category = "Containers"
	CategoryDatabase    Category = "Databases"
	CategoryStorage     Category = "Storage"
	CategoryIntegration Category = "Integration"
	CategoryIAM         Category = "IAM"
	CategoryStacks      Category = "Stacks"
	CategoryUnknown     Category = "Other"
)

// AllCategories defines the fixed tab order shown in the TUI. Entry
// points (networking) come first, then compute, data, the glue between
// services, identity and finally the deployment units that own it all.
var AllCategories = []Category{
	CategoryNetwork, CategoryEC2, CategoryLambda, CategoryContainers,
	CategoryDatabase, CategoryStorage, CategoryIntegration, CategoryIAM, CategoryStacks,
}

// Health summarizes a resource's state into one of three severities so the
// UI can color it consistently regardless of the underlying provider's own
// vocabulary (e.g. EC2 "running" vs RDS "available" both map to Healthy).
type Health string

const (
	HealthOK      Health = "ok"
	HealthWarn    Health = "warn"
	HealthDown    Health = "down"
	HealthUnknown Health = "unknown"
)

// Resource is one discovered cloud resource, normalized across providers.
type Resource struct {
	Provider  string // "aws", "gcp", "azure", ...
	Account   string // profile name / account alias, human-facing
	AccountID string // provider account/subscription/project id, if known
	Region    string
	Category  Category
	Type      string // "ec2-instance", "s3-bucket", "rds-instance", ...
	ID        string
	ARN       string // globally unique provider identifier, if the provider has one
	Name      string
	Status    string // raw provider status string; the TUI normalizes its style
	Health    Health
	Details   []Detail          // ordered key/value pairs for the detail view
	Tags      map[string]string // provider tags/labels, as set by the owner

	// Exposure says why the resource can be reached from the internet
	// ("internet-facing application load balancer", "public IP 1.2.3.4",
	// "function URL, auth NONE"), or is "" when it cannot as far as its
	// configuration shows. Security groups use it for inbound rules open
	// to any address.
	Exposure string

	// Aliases are other strings that identify this resource when another
	// resource points at it: a queue URL, a load balancer DNS name, a
	// bucket's S3 endpoint host. Relations are resolved against ARN and
	// these.
	Aliases []string

	// Relations are the links to other resources found in this one's
	// configuration (see Relation).
	Relations []Relation
}

// Key identifies a resource uniquely across every scanned account: the
// ARN when known, otherwise a composite of where it lives and its id.
func (r Resource) Key() string {
	if r.ARN != "" {
		return r.ARN
	}
	return r.Provider + ":" + r.Account + ":" + r.Region + ":" + r.Type + ":" + r.ID
}

// RelationKind names how two resources are linked. Every kind reads as
// "source <kind> target".
type RelationKind string

const (
	RelInvokes      RelationKind = "invokes"         // API route → Lambda, state machine → Lambda
	RelRoutesTo     RelationKind = "routes-to"       // CDN/LB/DNS → origin/target
	RelTriggers     RelationKind = "triggers"        // queue/stream → Lambda (event source mapping)
	RelPublishesTo  RelationKind = "publishes-to"    // SNS topic → subscriber
	RelNotifies     RelationKind = "notifies"        // S3 bucket → notification target
	RelTargets      RelationKind = "targets"         // EventBridge rule → target
	RelListensOn    RelationKind = "listens-on"      // EventBridge rule → event bus
	RelDeadLetters  RelationKind = "dead-letters-to" // anything → its DLQ
	RelUsesRole     RelationKind = "uses-role"       // compute → IAM role
	RelInNetwork    RelationKind = "in-network"      // resource → VPC/subnet
	RelSecuredBy    RelationKind = "secured-by"      // resource → security group
	RelAllowsFrom   RelationKind = "allows-from"     // security group → group it admits traffic from
	RelRunsIn       RelationKind = "runs-in"         // ECS service → cluster
	RelReads        RelationKind = "reads"           // compute → data
	RelWrites       RelationKind = "writes"          // compute → data
	RelReadsWrites  RelationKind = "reads/writes"    // compute → data
	RelUnclassified RelationKind = "related-to"
)

// Relation is one link from the resource that holds it to Target. Target
// is whatever the provider's configuration names — usually an ARN, but it
// may be an id, a URL or a DNS name; Graph resolves it to a scanned
// resource when it can.
//
// A relation is normally outgoing (holder → Target). Incoming is set when
// the link was found on the holder's side but points the other way — for
// example an ECS service that names the target group routing to it — so
// the holder is the target of Kind.
type Relation struct {
	Kind     RelationKind
	Target   string
	Via      string // where the link was found, e.g. "event source mapping", "origin"
	Incoming bool
}

// Edge is a relation that no resource's configuration holds: one the user
// added by hand. Both ends are resource keys (see Resource.Key), and it
// reads "From <Kind> To".
type Edge struct {
	From string
	Kind RelationKind
	To   string
}

// Detail is a single labeled field shown in a resource's detail card.
type Detail struct {
	Label string
	Value string
}

// Account is one credential/identity a provider discovered locally.
type Account struct {
	Provider string
	Name     string // profile name
	ID       string // account id, filled in lazily once resolved
	Region   string // default region for this account
}

// Region is one selectable location a provider can scan, e.g.
// {Code: "eu-west-1", Name: "Europe (Ireland)"}.
type Region struct {
	Code string
	Name string
}

// AccountStatus tracks the health of one account's most recent fetch.
type AccountStatus struct {
	Account       Account
	Health        Health
	Error         string
	ResourceCount int
	LastRefresh   time.Time
}
