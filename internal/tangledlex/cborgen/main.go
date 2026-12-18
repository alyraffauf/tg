package main

import (
	cbg "github.com/whyrusleeping/cbor-gen"

	lex "github.com/alyraffauf/tg/internal/tangledlex"
)

func main() {
	g := cbg.Gen{MaxStringLength: 1_000_000}
	groups := map[string][]any{
		"profiles": {
			lex.ActorDefs_ProfileViewBasic{},
			lex.ActorDefs_ProfileViewDetailed{},
			lex.ActorDefs_ViewerState{},
			lex.EmbedCommit{},
			lex.EmbedCommit_View{},
			lex.MarkupEmbedImage{},
			lex.MarkupEmbedVideo{},
		},
		"discussion": {
			lex.FeedComment{},
			lex.FeedReaction{},
			lex.MarkupMarkdown{},
			lex.MarkupMarkdown_Inline{},
			lex.MarkupMarkdown_MentionRecord{},
			lex.MarkupMarkdown_MentionUser{},
		},
		"identity": {
			lex.GitOid{},
			lex.GitRefs{},
			lex.GraphAttestation{},
			lex.KeySshKey{},
			lex.LabelDefinition{},
			lex.LabelDefs_LabelToken{},
			lex.RepoArtifact{},
		},
		"repositories": {
			lex.RepoDeclaration{},
			lex.RepoDefs_Language{},
			lex.RepoDefs_RepoViewBasic{},
			lex.RepoDefs_SourceExternal{},
			lex.RepoDefs_SourceTangled{},
			lex.RepoDefs_ViewerState{},
		},
		"changes": {
			lex.RepoManifest{},
			lex.RepoManifest_Declaration{},
			lex.ReviewPatch{},
			lex.ReviewPatch_Source{},
			lex.SnippetString{},
			lex.SnippetString_TextFile{},
		},
		"tickets": {
			lex.TrackDefs_TicketViewDetailed{},
			lex.TrackDefs_TicketViewDetailed_Body{},
			lex.TrackDefs_TicketViewDetailed_TangledLabels_Elem{},
			lex.TrackDefs_TicketViewDetailed_Title{},
			lex.TrackTicket{},
		},
	}
	for name, records := range groups {
		if err := g.WriteMapEncodersToFile("cbor_"+name+"_gen.go", "tangledlex", records...); err != nil {
			panic(err)
		}
	}
}
