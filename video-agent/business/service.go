// Package business contains the demo's durable business facts. It deliberately
// has no dependency on HTTP, the model, or the agent runtime.
package business

import (
	"fmt"
	"sync"
	"time"
)

type Video struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Creator      string `json:"creator"`
	Duration     string `json:"duration"`
	Cover        string `json:"cover"`
	CreatedAt    string `json:"createdAt"`
	Likes        int    `json:"likes"`
	Views        int    `json:"views"`
	PV           int    `json:"pv"`
	UV           int    `json:"uv"`
	WatchMinutes int    `json:"watchMinutes"`
	Summary      string `json:"summary"`
}
type Collection struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	VideoIDs  []string `json:"videoIds"`
	CreatedAt string   `json:"createdAt"`
}

type Comment struct {
	ID        string `json:"id"`
	VideoID   string `json:"videoId"`
	ParentID  string `json:"parentId,omitempty"`
	Author    string `json:"author"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
}

type Service struct {
	mu          sync.RWMutex
	videos      []Video
	comments    map[string][]Comment
	nextID      int
	collections []Collection
}

func NewService() *Service {
	return &Service{videos: []Video{
		{ID: "video-1", Title: "海边的傍晚", Creator: "Demo Creator", Duration: "00:28", Cover: "linear-gradient(135deg,#fa709a,#fee140)", CreatedAt: "2026-07-29", Likes: 188, Views: 4200, PV: 5100, UV: 3600, WatchMinutes: 820, Summary: "镜头记录傍晚海岸线、落日和慢速海浪，整体氛围安静温暖。"},
		{ID: "video-2", Title: "今日咖啡记录", Creator: "Demo Creator", Duration: "00:17", Cover: "linear-gradient(135deg,#30cfd0,#330867)", CreatedAt: "2026-07-28", Likes: 132, Views: 3150, PV: 4020, UV: 2800, WatchMinutes: 510, Summary: "从研磨咖啡豆到拉花完成的一杯拿铁制作记录，突出香气和细节。"},
		{ID: "video-3", Title: "城市散步", Creator: "Demo Creator", Duration: "00:35", Cover: "linear-gradient(135deg,#5ee7df,#b490ca)", CreatedAt: "2026-07-21", Likes: 76, Views: 1800, PV: 2060, UV: 1500, WatchMinutes: 610},
	}, comments: map[string][]Comment{
		"video-1": {{ID: "comment-1", VideoID: "video-1", Author: "小鹿", Content: "这个光线好温柔。", CreatedAt: "刚刚"}, {ID: "comment-2", VideoID: "video-1", Author: "阿星", Content: "想知道是哪里拍的。", CreatedAt: "2 分钟前"}, {ID: "comment-3", VideoID: "video-1", Author: "柚子", Content: "好治愈的画面！", CreatedAt: "5 分钟前"}},
		"video-2": {{ID: "comment-4", VideoID: "video-2", Author: "小明", Content: "咖啡豆是什么？", CreatedAt: "1 分钟前"}, {ID: "comment-5", VideoID: "video-2", Author: "米粒", Content: "这杯看起来太香了。", CreatedAt: "8 分钟前"}, {ID: "comment-6", VideoID: "video-2", Author: "乐乐", Content: "求同款杯子链接。", CreatedAt: "12 分钟前"}},
		"video-3": {},
	}, nextID: 2}
}

func (s *Service) WeeklyPopular(likeMin int) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Video, 0)
	for _, v := range s.videos {
		if v.Likes >= likeMin && v.CreatedAt >= "2026-07-25" {
			out = append(out, v)
		}
	}
	return out
}
func (s *Service) CreateCollection(title string, ids []string) (Collection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if title == "" || len(ids) == 0 {
		return Collection{}, fmt.Errorf("collection title and at least one video are required")
	}
	for _, id := range ids {
		if !s.hasVideo(id) {
			return Collection{}, fmt.Errorf("video %q not found", id)
		}
	}
	c := Collection{ID: fmt.Sprintf("collection-%d", len(s.collections)+1), Title: title, VideoIDs: append([]string(nil), ids...), CreatedAt: time.Now().Format("15:04")}
	s.collections = append(s.collections, c)
	return c, nil
}

func (s *Service) ListCollections() []Collection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	collections := make([]Collection, 0, len(s.collections))
	return append(collections, s.collections...)
}
func (s *Service) ReplyComment(commentID, content string) (Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for videoID, items := range s.comments {
		for _, c := range items {
			if c.ID == commentID {
				if content == "" {
					return Comment{}, fmt.Errorf("reply content is required")
				}
				reply := Comment{ID: fmt.Sprintf("reply-%d", s.nextID), VideoID: videoID, ParentID: commentID, Author: "Demo Creator", Content: content, CreatedAt: time.Now().Format("15:04")}
				s.nextID++
				s.comments[videoID] = append([]Comment{reply}, s.comments[videoID]...)
				return reply, nil
			}
		}
	}
	return Comment{}, fmt.Errorf("comment %q not found", commentID)
}

func (s *Service) ListVideos() []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Video(nil), s.videos...)
}

func (s *Service) ListComments(videoID string) ([]Comment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.hasVideo(videoID) {
		return nil, fmt.Errorf("video %q not found", videoID)
	}
	comments := make([]Comment, 0, len(s.comments[videoID]))
	return append(comments, s.comments[videoID]...), nil
}

func (s *Service) CreateComment(videoID, content string) (Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasVideo(videoID) {
		return Comment{}, fmt.Errorf("video %q not found", videoID)
	}
	if len([]rune(content)) == 0 || len([]rune(content)) > 140 {
		return Comment{}, fmt.Errorf("comment must contain 1-140 characters")
	}
	c := Comment{ID: fmt.Sprintf("comment-%d", s.nextID), VideoID: videoID, Author: "Demo User", Content: content, CreatedAt: time.Now().Format("15:04")}
	s.nextID++
	s.comments[videoID] = append([]Comment{c}, s.comments[videoID]...)
	return c, nil
}

func (s *Service) hasVideo(id string) bool {
	for _, v := range s.videos {
		if v.ID == id {
			return true
		}
	}
	return false
}
