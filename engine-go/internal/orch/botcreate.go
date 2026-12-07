package orch

// create_bot: a run creates a persistent bot (a permanent teammate in the
// owner's sidebar), optionally with a first task. The agent-facing twin of
// POST /api/bots; field limits and the 200-bot cap come from contracts.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/templates"
	"github.com/synus/hub/internal/wire"
)

// kindBotUpdate is the user-scoped sync event the sidebar listens to.
const kindBotUpdate = "bot_update"

// GuardUnknownTemplate: create_bot named a template slug the gallery lacks.
const GuardUnknownTemplate = "unknown_template"


// botCreateState remembers, per sender task, how many bots it created and the
// request ids it used (idempotency). In memory: a run lives in one hub process.
type botCreateState struct {
	count int
	reqs  map[string]string // request_id -> bot id
	seen  time.Time
}

const maxBotCreateStates = 2000

// botUpdateView mirrors httpapi.botView, the payload of bot_update events.
type botUpdateView struct {
	ID           string `json:"id"`
	Handle       string `json:"handle"`
	Name         string `json:"name"`
	Label        string `json:"label"`
	Instructions string `json:"instructions"`
	Avatar       struct {
		Shape string `json:"shape"`
		Color int    `json:"color"`
	} `json:"avatar"`
	FolderID     *string `json:"folder_id"`
	ProjectID    *string `json:"project_id"`
	Pinned       bool    `json:"pinned"`
	Hidden       bool    `json:"hidden"`
	Sort         int     `json:"sort"`
	Model        string  `json:"model"`
	NodeID       string  `json:"node_id"`
	Notify       bool    `json:"notify"`
	IsDefault    bool    `json:"is_default"`
	DMThreadID   *string `json:"dm_thread_id"`
	MemoryPolicy string  `json:"memory_policy"`
	CreatedAt    int64   `json:"created_at"`
	UpdatedAt    int64   `json:"updated_at"`
	ArchivedAt   *int64  `json:"archived_at"`
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func botUpdateOf(b contracts.Bot) botUpdateView {
	v := botUpdateView{ID: b.ID, Handle: b.Handle, Name: b.Name, Label: b.Label, Instructions: b.Instructions,
		FolderID: nonEmptyPtr(b.FolderID), ProjectID: nonEmptyPtr(b.ProjectID), Pinned: b.Pinned, Hidden: b.Hidden, Sort: b.Sort,
		Model: b.Model, NodeID: b.NodeID, Notify: b.Notify, IsDefault: b.IsDefault, DMThreadID: nonEmptyPtr(b.DMThreadID),
		MemoryPolicy: b.MemoryPolicy, CreatedAt: b.CreatedAt.Unix(), UpdatedAt: b.UpdatedAt.Unix()}
	v.Avatar.Shape, v.Avatar.Color = b.Avatar.Shape, b.Avatar.Color
	if v.Avatar.Shape == "" {
		v.Avatar.Shape = contracts.DefaultBotShape
	}
	if v.Avatar.Color < 1 || v.Avatar.Color > 10 {
		v.Avatar.Color = 6
	}
	if v.MemoryPolicy == "" {
		v.MemoryPolicy = contracts.MemorySharedPrivate
	}
	if b.ArchivedAt != nil {
		a := b.ArchivedAt.Unix()
		v.ArchivedAt = &a
	}
	return v
}

// CreateBotFor creates a persistent bot for the user on behalf of the sender
// task. Idempotent per sender task + request id; at most
// contracts.MaxBotCreatesPerRun creations per sender task. The new bot runs on
// the sender's server (Auto when the sender runs in the cloud), its main chat
// inherits the sender chat's Bypass, and a given first task starts at once with
// the answer coming back to the sender.
func (o *Orch) CreateBotFor(ctx context.Context, in contracts.BotCreateIn) (contracts.BotCreateOut, error) {
	bs, _, ok := o.botStores()
	if !ok {
		return contracts.BotCreateOut{}, botErr(http.StatusNotImplemented, contracts.GuardNotAvailable, "bots are not available on this hub")
	}
	bad := func(e *contracts.BotFieldError) error { return botErr(http.StatusBadRequest, e.Code, e.Message) }
	look := contracts.BotAvatar{Shape: contracts.DefaultBotShape}
	if slug := strings.TrimSpace(in.Template); slug != "" {
		tpl, found := templates.GalleryTemplate(slug)
		if !found {
			return contracts.BotCreateOut{}, botErr(http.StatusBadRequest, GuardUnknownTemplate,
				"no template with that slug; list_bots shows the templates")
		}
		if strings.TrimSpace(in.Name) == "" {
			in.Name = tpl.Name
		}
		if strings.TrimSpace(in.Label) == "" {
			in.Label = tpl.Label
		}
		in.Instructions = templates.BotInstructions(tpl, in.Instructions)
		look = contracts.BotAvatar{Shape: tpl.Look.Shape, Color: tpl.Look.Color}
	}
	name, ferr := contracts.CleanBotName(in.Name)
	if ferr != nil {
		return contracts.BotCreateOut{}, bad(ferr)
	}
	label, ferr := contracts.CleanBotLabel(in.Label)
	if ferr != nil {
		return contracts.BotCreateOut{}, bad(ferr)
	}
	if ferr = contracts.CheckBotInstructions(in.Instructions); ferr != nil {
		return contracts.BotCreateOut{}, bad(ferr)
	}
	task := strings.TrimSpace(in.Task)
	if len([]rune(task)) > contracts.MaxBotLinkText || len(in.RequestID) > 128 || in.SenderTask.ID == "" {
		return contracts.BotCreateOut{}, botErr(http.StatusBadRequest, contracts.GuardInvalidReq,
			"name is required; task up to 8000 characters")
	}

	o.botCreateMu.Lock()
	if o.botCreates == nil || len(o.botCreates) > maxBotCreateStates {
		o.botCreates = map[string]*botCreateState{}
	}
	key := in.UserID + "\x1f" + in.SenderTask.ID
	st := o.botCreates[key]
	if st == nil {
		st = &botCreateState{reqs: map[string]string{}}
		o.botCreates[key] = st
	}
	st.seen = time.Now()
	if in.RequestID != "" {
		if id, dup := st.reqs[in.RequestID]; dup {
			if b, err := bs.GetBot(ctx, in.UserID, id); err == nil && b.ArchivedAt == nil {
				o.botCreateMu.Unlock()
				return contracts.BotCreateOut{Bot: b, Duplicate: true}, nil
			}
		}
	}
	if st.count >= contracts.MaxBotCreatesPerRun {
		o.botCreateMu.Unlock()
		return contracts.BotCreateOut{}, botErr(http.StatusTooManyRequests, contracts.GuardRunBotCap,
			"you already created 8 bots in this run; reuse them with list_bots and message_bot")
	}
	// The default bot first, so the user's first created bot never becomes the default.
	if _, err := bs.DefaultBot(ctx, in.UserID); err != nil {
		o.botCreateMu.Unlock()
		return contracts.BotCreateOut{}, botErr(http.StatusInternalServerError, "internal", "could not load bots")
	}
	all, err := bs.ListBots(ctx, in.UserID, true)
	if err != nil {
		o.botCreateMu.Unlock()
		return contracts.BotCreateOut{}, botErr(http.StatusInternalServerError, "internal", "could not load bots")
	}
	if len(all) >= contracts.MaxBotsPerUser {
		o.botCreateMu.Unlock()
		return contracts.BotCreateOut{}, botErr(http.StatusConflict, contracts.GuardBotLimit, "the user has reached the bot limit (200)")
	}
	nodeID := in.SenderTask.NodeID
	if nodeID == cloudNodeID {
		nodeID = ""
	}
	if look.Color < 1 || look.Color > 10 {
		look.Color = len(all)%10 + 1
	}
	b, err := bs.CreateBot(ctx, contracts.Bot{
		UserID: in.UserID, Name: name, Label: label, Instructions: in.Instructions,
		Avatar: look,
		NodeID: nodeID, Notify: true, MemoryPolicy: contracts.MemorySharedPrivate,
	})
	if err != nil {
		o.botCreateMu.Unlock()
		log.Printf("orch: create bot for task %s: %v", in.SenderTask.ID, err)
		return contracts.BotCreateOut{}, botErr(http.StatusInternalServerError, "internal", "could not create the bot")
	}
	st.count++
	if in.RequestID != "" {
		st.reqs[in.RequestID] = b.ID
	}
	o.botCreateMu.Unlock()

	log.Printf("audit: bot created by agent user=%s bot=%s task=%s", in.UserID, b.ID, in.SenderTask.ID)

	// The bot's main chat inherits the sender chat's Bypass, so a team made by a
	// Bypass bot does not stall on approvals.
	if in.SenderTask.ThreadID != "" && o.ThreadApprovals(ctx, in.UserID, in.SenderTask.ThreadID) == wire.ApprovalsBypass {
		if dm, err := o.EnsureBotDM(ctx, in.UserID, b); err != nil {
			log.Printf("orch: open the DM of new bot %s: %v", b.ID, err)
		} else if err := o.st.PutThreadSettings(ctx, contracts.ThreadSettings{ThreadID: dm.ID, UserID: in.UserID, Bypass: true}); err != nil {
			log.Printf("orch: bypass for new bot %s: %v", b.ID, err)
		}
		if cur, err := bs.GetBot(ctx, in.UserID, b.ID); err == nil {
			b = cur
		}
	}

	o.link.Emit(ctx, in.UserID, "", kindBotUpdate, botUpdateOf(b))
	o.saveCreatedNote(ctx, in.UserID, in.SenderTask.ThreadID, b)

	out := contracts.BotCreateOut{Bot: b}
	if task != "" {
		rid := ""
		if in.RequestID != "" {
			rid = in.RequestID + ":task"
		}
		m, err := o.MessageBot(ctx, contracts.BotMessageIn{UserID: in.UserID, Sender: in.SenderTask, To: b.ID, Text: task, ExpectReply: true, RequestID: rid})
		if err != nil {
			out.TaskErr = botMsgErrText(err)
		} else {
			out.Delivered, out.TaskID = true, m.TaskID
		}
		if cur, err := bs.GetBot(ctx, in.UserID, b.ID); err == nil {
			out.Bot = cur
		}
	}
	return out, nil
}

func botMsgErrText(err error) string {
	var be *contracts.BotMsgError
	if errors.As(err, &be) {
		return be.Code + ": " + be.Message
	}
	return err.Error()
}

// saveCreatedNote posts the plain system note "Created bot @handle" in the
// sender's chat.
func (o *Orch) saveCreatedNote(ctx context.Context, userID, threadID string, b contracts.Bot) {
	if threadID == "" {
		return
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: threadID, Role: "system", Content: "Created bot @" + b.Handle,
		CreatedAt: time.Now().UTC(), AuthorKind: contracts.AuthorSystem}
	if err := o.st.SaveMessage(ctx, userID, msg); err != nil {
		log.Printf("orch: save created-bot note in %s: %v", threadID, err)
		return
	}
	o.link.Emit(ctx, userID, threadID, wire.KindMessage, wire.MessageOf(msg))
}
