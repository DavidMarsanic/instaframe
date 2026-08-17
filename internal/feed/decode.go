package feed

import "encoding/json"

func decodePosts(raw string) ([]Post, error) {
	var posts []Post
	if err := json.Unmarshal([]byte(raw), &posts); err != nil {
		return nil, err
	}
	return posts, nil
}

type rawImg struct {
	Src string `json:"src"`
	Alt string `json:"alt"`
}

func decodeRawImgs(raw string) ([]rawImg, error) {
	var imgs []rawImg
	if err := json.Unmarshal([]byte(raw), &imgs); err != nil {
		return nil, err
	}
	return imgs, nil
}
