package business

import "testing"

func TestVideoWithoutCommentsReturnsEmptyList(t *testing.T) {
	s := NewService()
	comments, err := s.ListComments("video-3")
	if err != nil {
		t.Fatal(err)
	}
	if comments == nil || len(comments) != 0 {
		t.Fatalf("expected a non-nil empty comment list, got %#v", comments)
	}
}

func TestCommentsAreScopedAndCreated(t *testing.T) {
	s := NewService()
	if _, err := s.ListComments("missing"); err == nil {
		t.Fatal("missing video must fail")
	}
	c, err := s.CreateComment("video-1", "很喜欢这个镜头")
	if err != nil {
		t.Fatal(err)
	}
	comments, err := s.ListComments("video-1")
	if err != nil || comments[0].ID != c.ID {
		t.Fatalf("created comment was not returned first: %#v, %v", comments, err)
	}
	if _, err := s.CreateComment("video-1", ""); err == nil {
		t.Fatal("empty comment must fail")
	}
}
