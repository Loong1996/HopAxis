package control

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func chatGuided(s *Server, tx *sql.Tx, a chatActor, p botPolicy, line string) (botReply, error) {
	q, e := s.readSequence(tx, a)
	if e != nil {
		return botReply{}, e
	}
	req := guideRequest{ID: q.ID, Revision: q.Revision}
	prefix := "ai"
	if a.Admin {
		prefix = "ops ai"
	}
	op, args, _ := strings.Cut(strings.TrimSpace(line), " ")
	switch op {
	case "", "help":
		text := "发送 /" + prefix + " 后写下操作，用换行或分号分隔，最多 12 步。"
		if a.Admin {
			text += "\n示例：给测试账号调账并续期"
		} else {
			text += "\n示例：创建自助规则"
		}
		text += "\n用 resume 继续核对，next 进入下一步，cancel 取消剩余操作。每一步都需亲自确认。原消息由你自行管理。"
		return message(text, botButton{"继续核对", prefix + " resume"}), nil
	case "confirm", "answer", "choice", "more":
		req.Action = op
		req.Token, req.Text, _ = strings.Cut(args, " ")
		if req.Token == "" {
			return message("需要原问题的短时凭据，请发送 /" + prefix + " resume 重新读取。"), nil
		}
	case "resume", "next", "cancel", "back":
		req.Action = op
		if args != "" && !identity.Matches(args, q.ID+"."+strconv.FormatInt(q.Revision, 10)) {
			return message("此按钮属于旧步骤。请重新读取。"), nil
		}
	default:
		req.Action = "begin"
		req.Text = line
	}
	result, e := s.advanceGuide(tx, a, p, req)
	if e != nil {
		return botReply{}, e
	}
	cursor := result.ID + "." + strconv.FormatInt(result.Revision, 10)
	head := fmt.Sprintf("步骤 %d / %d · %s\n", result.Index+1, len(result.Steps), result.Steps[result.Index])
	cancel := botButton{"取消剩余", prefix + " cancel " + cursor}
	resume := botButton{"核对最新回执", prefix + " resume"}
	var buttons []botButton
	var body string
	switch result.Stage {
	case "asking":
		body = result.Prompt
		for i, option := range result.Options {
			label := botText(option.Label, 36)
			body += fmt.Sprintf("\n%d. %s", i+1, label)
			buttons = append(buttons, botButton{strconv.Itoa(i+1) + " " + label, prefix + " choice " + result.Token + " " + strconv.Itoa(i)})
		}
		body += "\n也可发送 /" + prefix + " answer " + result.Token + " 填写值"
		if result.Page != 0 {
			buttons = append(buttons, botButton{"上一页", prefix + " more " + result.Token + " prev"})
		}
		if result.More {
			buttons = append(buttons, botButton{"下一页", prefix + " more " + result.Token + " next"})
		}
		buttons = append(buttons, botButton{"重填本步", prefix + " back " + cursor}, cancel)
	case "review":
		if len([]rune(result.Summary)) > 1150 {
			return botReply{}, problem(422, "变更范围过大，请使用网页逐项核对")
		}
		body = result.Summary + "\n确认只执行这一步。3 分钟内发送 /" + prefix + " confirm " + result.Token
		buttons = []botButton{{"确认本步", prefix + " confirm " + result.Token}, {"重填本步", prefix + " back " + cursor}, cancel}
	case "waiting":
		body = "已提交，等待业务回执。请先核对结果。"
		buttons = []botButton{resume, cancel}
	case "ready":
		body = "本步已完成，下一项尚未执行。"
		buttons = []botButton{{"继续", prefix + " next " + cursor}, cancel}
	case "canceled":
		body = "已取消后续步骤。已提交的操作仍由原业务处理。"
	case "completed":
		body = "全部步骤已完成。"
	case "failed":
		body = "当前步骤失败，后续操作已停止。请核对业务记录。"
	default:
		body = "请重新核对当前步骤。"
	}
	return message(head+body, buttons...), nil
}
