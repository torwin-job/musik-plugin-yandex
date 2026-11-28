package main

import "testing"

func TestSearchShareKeepsAlbumsAndArtists(t *testing.T) {
	artists, albums, tracks := searchShare(12, 10, 10, 10)
	if artists != 4 || albums != 4 || tracks != 4 {
		t.Fatalf("share = %d artists, %d albums, %d tracks", artists, albums, tracks)
	}
	artists, albums, tracks = searchShare(20, 2, 1, 30)
	if artists != 2 || albums != 1 || tracks != 17 {
		t.Fatalf("spare slots = %d artists, %d albums, %d tracks", artists, albums, tracks)
	}
	artists, albums, tracks = searchShare(8, 0, 0, 40)
	if artists != 0 || albums != 0 || tracks != 8 {
		t.Fatalf("tracks only = %d %d %d", artists, albums, tracks)
	}
}
