package board

import (
	"errors"
	"slices"
	"strings"
	"time"
)

type Comment struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

func (c *Card) Discuss(action, id, text string, at time.Time) error {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 4096 {
		return errors.New("内容不能为空或超过 4 KiB")
	}
	switch action {
	case "criteria":
		if Terminal(c.State) {
			return errors.New("已结束的任务不能更改完成标准")
		}
		c.DoneMeans = text
	case "comment":
		if id == "" || len(id) > 128 {
			return errors.New("评论编号无效")
		}
		for _, v := range c.Comments {
			if v.ID == id {
				return nil
			}
		}
		if len(c.Comments) >= 200 {
			return errors.New("评论已达 200 条")
		}
		c.Comments = append(slices.Clone(c.Comments), Comment{id, text, at})
	default:
		return errors.New("未知的卡片操作")
	}
	return nil
}

const userWordsTitle = "用户原话"

func (c Card) Assignment() Card {
	if c.DoneMeans != "" {
		c.Body += "\n\n完成标准\n" + c.DoneMeans
	}
	if c.UserWords != "" {
		c.Body += "\n\n" + userWordsTitle + "\n" + c.UserWords
	}
	for _, v := range c.Comments {
		c.Body += "\n\n评论\n" + v.Text
	}
	for _, v := range c.Answers {
		c.Body += "\n\n回答\n" + v.Text
	}
	return c
}
