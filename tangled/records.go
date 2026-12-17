package tangled

import (
	"bytes"
	"encoding/json"

	"github.com/alyraffauf/tg/atproto"
)

const (
	FeedCommentCollection     = "org.tangled.feed.comment"
	FeedReactionCollection    = "org.tangled.feed.reaction"
	RefsCollection            = "org.tangled.git.refs"
	IssueCollection           = "org.tangled.track.ticket"
	PullCollection            = IssueCollection
	PatchCollection           = "org.tangled.review.patch"
	ArtifactCollection        = "org.tangled.repo.artifact"
	StringCollection          = "org.tangled.snippet.string"
	SSHKeyCollection          = "org.tangled.key.sshKey"
	RepoCollection            = "org.tangled.repo.manifest"
	DeclarationCollection     = "org.tangled.repo.declaration"
	AttestationCollection     = "org.tangled.graph.attestation"
	CollaboratorCollection    = "org.tangled.graph.collaborator"
	LabelDefinitionCollection = "org.tangled.label.definition"
	ActorProfileCollection    = "org.tangled.actor.profile"

	GitOIDType = "org.tangled.git.oid"

	// LabelTokenType is the only tangledLabels union member tg understands.
	LabelTokenType = "org.tangled.label.defs#labelToken" //nolint:gosec // lexicon type identifier, not a credential

	ImageEmbedType = "org.tangled.markup.embed.image"
	VideoEmbedType = "org.tangled.markup.embed.video"
)

type Markdown struct {
	Type  string       `json:"$type"`
	Text  string       `json:"text"`
	Blobs []MediaEmbed `json:"blobs,omitempty"`
}

// MediaEmbed is a union member in org.tangled.markup.markdown#main.blobs,
// holding either an image or an MP4 video blob.
type MediaEmbed struct {
	Type  string        `json:"$type"`
	Image *atproto.Blob `json:"image,omitempty"`
	Video *atproto.Blob `json:"video,omitempty"`
}

type Ticket struct {
	Assignees    []string  `json:"assignees,omitempty"`
	Type         string    `json:"$type"`
	Title        Markdown  `json:"title"`
	Body         *Markdown `json:"body,omitempty"`
	State        string    `json:"state"`
	TargetBranch string    `json:"targetBranch,omitempty"`
	// TangledLabels are repository label applications, not ATProto self-labels.
	TangledLabels []LabelToken `json:"tangledLabels,omitempty"`
	CreatedAt     string       `json:"createdAt"`
}

// LabelToken applies a label definition to a ticket. Key is the record key of
// an org.tangled.label.definition in the ticket's repository.
type LabelToken struct {
	Type string `json:"$type"`
	Key  string `json:"key"`
}

// UnmarshalJSON accepts historical knot tickets whose title predates inline markup.
// Marshaling always uses the current structured title.
func (t *Ticket) UnmarshalJSON(data []byte) error {
	type ticketFields Ticket
	var fields ticketFields
	var wire struct {
		*ticketFields

		Title json.RawMessage `json:"title"`
	}
	wire.ticketFields = &fields
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	wire.Title = bytes.TrimSpace(wire.Title)
	var text string
	if len(wire.Title) > 0 && wire.Title[0] == '"' {
		if err := json.Unmarshal(wire.Title, &text); err != nil {
			return err
		}
		fields.Title = Markdown{Type: "org.tangled.markup.markdown#inline", Text: text}
	} else if len(wire.Title) > 0 {
		if err := json.Unmarshal(wire.Title, &fields.Title); err != nil {
			return err
		}
	}
	*t = Ticket(fields)
	return nil
}

// ManifestSource describes the upstream repository a Tangled repository was
// forked or imported from.
type ManifestSource struct {
	Type string `json:"$type"`
	DID  string `json:"did,omitempty"`
	URI  string `json:"uri,omitempty"`
}

type Manifest struct {
	Type        string `json:"$type"`
	Declaration struct {
		Owner string `json:"owner"`
		Name  string `json:"name"`
	} `json:"declaration"`
	Description        *string         `json:"description,omitempty"`
	Website            *string         `json:"website,omitempty"`
	Spindle            *string         `json:"spindle,omitempty"`
	Topics             []string        `json:"topics,omitempty"`
	Source             *ManifestSource `json:"source,omitempty"`
	Visibility         string          `json:"visibility,omitempty"`
	ContributionPolicy string          `json:"contributionPolicy,omitempty"`
	CreatedAt          string          `json:"createdAt"`
}

type Patch struct {
	URI   string `json:"uri"`
	CID   string `json:"cid"`
	Value struct {
		Ticket string `json:"ticket"`
		Base   struct {
			OID string `json:"oid"`
		} `json:"base"`
		Head struct {
			OID string `json:"oid"`
		} `json:"head"`
		Source *struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		} `json:"source,omitempty"`
		Editor    string `json:"x-tngl-editor,omitempty"`
		CreatedAt string `json:"createdAt"`
	} `json:"value"`
}

// GitOID identifies a git commit or tag object in an org.tangled.git.oid union.
type GitOID struct {
	Type string `json:"$type"`
	OID  string `json:"oid"`
}

// Artifact is an org.tangled.repo.artifact record attached to a git object.
type Artifact struct {
	Type      string        `json:"$type"`
	Subject   GitOID        `json:"subject"`
	Name      string        `json:"name"`
	Artifact  *atproto.Blob `json:"artifact"`
	CreatedAt string        `json:"createdAt"`
	Editor    string        `json:"x-tngl-editor,omitempty"`
}
