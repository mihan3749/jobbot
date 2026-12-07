package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"jobbot/internal/config"
	"jobbot/internal/llm"
	"jobbot/internal/model"
	"jobbot/internal/resume"
	"jobbot/internal/store"
	"jobbot/internal/telegram"
)

type LanguageModel interface {
	Fingerprint(task string) string
	Criteria(context.Context, string) (model.Criteria, error)
	Resume(context.Context, string) (model.Resume, error)
	Rank(context.Context, model.Criteria, *model.Resume, []model.Vacancy) ([]model.Evaluation, error)
}

type App struct {
	config   config.Config
	store    store.Store
	llm      LanguageModel
	telegram telegram.Client
	chats    map[int64]*dialog
	sequence int64
	rankMu   sync.Mutex
}

type dialog struct {
	awaitingFile bool
	deleteToken  string
	search       *searchResults
}

type searchResults struct {
	token string
	rows  []model.Match
}

func New(cfg config.Config, db store.Store, engine LanguageModel, client telegram.Client) *App {
	return &App{config: cfg, store: db, llm: engine, telegram: client, chats: make(map[int64]*dialog),
		sequence: time.Now().UnixMilli()}
}

func (a *App) Poll(ctx context.Context, username string) {
	var offset int64
	for ctx.Err() == nil {
		updates, err := a.telegram.Updates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Print(err)
			select {
			case <-time.After(3 * time.Second):
			case <-ctx.Done():
			}
			continue
		}
		for _, update := range updates {
			if ctx.Err() != nil {
				return
			}
			if err := a.Handle(ctx, username, update); err != nil {
				log.Printf("Telegram update failed (%T)", err)
			}
			offset = update.ID + 1
		}
	}
}

func (a *App) Handle(ctx context.Context, username string, update telegram.Update) error {
	if message := update.Message; message != nil && message.From != nil && !message.From.IsBot &&
		message.Chat.Type == "private" && message.From.ID > 0 && message.Chat.ID == message.From.ID {
		id := message.From.ID
		if err := a.store.Register(ctx, id); err != nil {
			return a.unexpected(ctx, id, err)
		}
		return a.unexpected(ctx, id, a.message(ctx, username, id, message))
	}
	if cb := update.Callback; cb != nil && !cb.From.IsBot && cb.Message != nil &&
		cb.Message.Chat.Type == "private" && cb.From.ID > 0 && cb.Message.Chat.ID == cb.From.ID {
		if err := a.telegram.Answer(ctx, cb.ID); err != nil {
			log.Print(err)
		}
		return a.unexpected(ctx, cb.From.ID, a.callback(ctx, cb.From.ID, cb.Data))
	}
	return nil
}

func (a *App) unexpected(ctx context.Context, id int64, err error) error {
	if err != nil && ctx.Err() == nil {
		_ = a.telegram.Send(ctx, id, "Не удалось выполнить запрос. Попробуйте ещё раз.", nil)
	}
	return err
}

func (a *App) state(id int64) *dialog {
	if a.chats[id] == nil {
		a.chats[id] = &dialog{}
	}
	return a.chats[id]
}

func (a *App) token() string {
	a.sequence++
	return strconv.FormatInt(a.sequence, 36)
}

const help = `/search — найти вакансии
/criteria — задать критерии
/profile — просмотреть профиль
/resume — загрузить или удалить резюме
/subscriptions — настроить уведомления
/delete_data — удалить сохранённые данные
/help — справка

Пример: «Ищу backend на Go, опыт 1 год, от 120 тысяч рублей, удалённо».`

func (a *App) message(ctx context.Context, username string, id int64, msg *telegram.Message) error {
	if msg.Document != nil {
		return a.handleResume(ctx, id, *msg.Document)
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return a.telegram.Send(ctx, id, "Пришлите критерии текстом или используйте /help.", nil)
	}
	if strings.HasPrefix(text, "/") {
		command, args, _ := strings.Cut(text, " ")
		name, mention, _ := strings.Cut(command, "@")
		if mention != "" && !strings.EqualFold(mention, username) {
			return nil
		}
		if name != "/help" {
			a.state(id).awaitingFile = false
		}
		switch name {
		case "/start", "/help":
			return a.telegram.Send(ctx, id, a.modeNotice()+help, nil)
		case "/criteria":
			if args != "" {
				return a.saveCriteria(ctx, id, strings.TrimSpace(args))
			}
			return a.telegram.Send(ctx, id, "Пришлите новые критерии одним сообщением.", nil)
		case "/profile":
			return a.showProfile(ctx, id)
		case "/resume":
			return a.resumeOffer(ctx, id)
		case "/subscriptions":
			return a.subscriptions(ctx, id)
		case "/delete_data":
			return a.deleteOffer(ctx, id)
		case "/search":
			return a.search(ctx, id)
		default:
			return a.telegram.Send(ctx, id, "Список команд доступен через /help.", nil)
		}
	}
	if a.state(id).awaitingFile {
		return a.telegram.Send(ctx, id, "Прикрепите резюме как файл PDF, DOCX или TXT. Для отмены используйте /profile.", nil)
	}
	return a.saveCriteria(ctx, id, text)
}

func (a *App) callback(ctx context.Context, id int64, data string) error {
	if _, err := a.store.Profile(ctx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return a.telegram.Send(ctx, id, "Для начала работы используйте /start.", nil)
		}
		return err
	}
	d := a.state(id)
	switch data {
	case "criteria":
		d.awaitingFile = false
		return a.telegram.Send(ctx, id, "Пришлите новые критерии одним сообщением.", nil)
	case "resume":
		return a.resumeOffer(ctx, id)
	case "resume:consent":
		d.awaitingFile = true
		return a.telegram.Send(ctx, id, "Прикрепите резюме как файл PDF, DOCX или TXT до 5 МиБ.", nil)
	case "resume:delete":
		d.awaitingFile, d.search = false, nil
		if err := a.store.DeleteResume(ctx, id); err != nil {
			return err
		}
		return a.telegram.Send(ctx, id, "Резюме удалено.", nil)
	case "subscriptions":
		return a.subscriptions(ctx, id)
	case "subscriptions:on", "subscriptions:off":
		if err := a.store.Subscribe(ctx, id, data == "subscriptions:on"); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return a.telegram.Send(ctx, id, "Сначала задайте критерии с помощью /criteria.", nil)
			}
			return err
		}
		return a.subscriptions(ctx, id)
	case "delete":
		return a.deleteOffer(ctx, id)
	case "delete:cancel":
		d.deleteToken = ""
		return a.telegram.Send(ctx, id, "Удаление отменено.", nil)
	case "search":
		d.awaitingFile = false
		return a.search(ctx, id)
	}
	if token, ok := strings.CutPrefix(data, "delete:confirm:"); ok && token != "" && token == d.deleteToken {
		if err := a.store.DeleteUser(ctx, id); err != nil {
			return err
		}
		delete(a.chats, id)
		return a.telegram.Send(ctx, id, "Профиль, резюме, оценки и история уведомлений удалены. Для начала работы используйте /start.", nil)
	}
	return a.searchCallback(ctx, id, data)
}

func (a *App) saveCriteria(ctx context.Context, id int64, query string) error {
	if query == "" || llm.LimitText(query, 2500) != query {
		return a.telegram.Send(ctx, id, "Пришлите критерии текстом до 2500 символов.", nil)
	}
	p, err := a.store.Profile(ctx, id)
	if err != nil {
		return err
	}
	if p.Query != query || p.Criteria == nil {
		value, err := a.llm.Criteria(ctx, query)
		if err != nil {
			log.Printf("Criteria processing failed (%v)", err)
			return a.telegram.Send(ctx, id, "Не удалось разобрать критерии. Уточните специальность или навыки и попробуйте снова.", nil)
		}
		if err := a.store.SaveCriteria(ctx, id, query, value); err != nil {
			return err
		}
		a.state(id).search = nil
		p.Criteria = &value
	}
	return a.telegram.Send(ctx, id, a.modeNotice()+"Критерии сохранены.\n"+criteriaText(p.Criteria),
		telegram.Keyboard{{{Text: "Найти вакансии", Data: "search"}}})
}

func (a *App) resumeOffer(ctx context.Context, id int64) error {
	a.state(id).awaitingFile = false
	p, err := a.store.Profile(ctx, id)
	if err != nil {
		return err
	}
	text := "Перед обработкой из текста будут удалены типовые контакты. Оставшийся текст будет передан стороннему API OpenRouter и поставщику модели. В JobBot сохраняются извлечённые профессиональные сведения."
	button := "Согласен и хочу загрузить"
	if a.config.Mode == "demo-offline" {
		text = "Резюме будет обработано локально в учебном режиме. В JobBot сохраняются извлечённые профессиональные сведения."
		button = "Загрузить"
	}
	keyboard := telegram.Keyboard{{{Text: button, Data: "resume:consent"}}}
	if p.Resume != nil {
		keyboard = append(keyboard, []telegram.Button{{Text: "Удалить резюме", Data: "resume:delete"}})
	}
	return a.telegram.Send(ctx, id, text, keyboard)
}

func (a *App) handleResume(ctx context.Context, id int64, file telegram.Document) error {
	d := a.state(id)
	if !d.awaitingFile {
		return a.resumeOffer(ctx, id)
	}
	switch strings.ToLower(path.Ext(file.Filename)) {
	case ".pdf", ".docx", ".txt":
	default:
		return a.telegram.Send(ctx, id, "Поддерживаются PDF, DOCX и TXT в UTF-8.", nil)
	}
	if file.Size > resume.MaxFile {
		return a.telegram.Send(ctx, id, "Размер файла превышает 5 МиБ.", nil)
	}
	data, err := a.telegram.Download(ctx, file.FileID, resume.MaxFile)
	if err != nil {
		return a.telegram.Send(ctx, id, "Не удалось скачать файл. Пришлите его снова.", nil)
	}
	text, err := resume.Extract(ctx, file.Filename, data)
	if err != nil {
		return a.telegram.Send(ctx, id, "Не удалось прочитать резюме. Пришлите PDF с текстовым слоем, DOCX или TXT в UTF-8.", nil)
	}
	text = llm.LimitText(resume.Redact(text), 15_000)
	if text == "" {
		return a.telegram.Send(ctx, id, "В файле нет текста для обработки.", nil)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(a.llm.Fingerprint("resume")+"\n"+text)))
	p, err := a.store.Profile(ctx, id)
	if err != nil {
		return err
	}
	if p.ResumeHash != hash || p.Resume == nil {
		value, err := a.llm.Resume(ctx, text)
		if err != nil {
			log.Printf("Resume processing failed (%v)", err)
			return a.telegram.Send(ctx, id, "Не удалось обработать резюме. Пришлите файл ещё раз.", nil)
		}
		if err := a.store.SaveResume(ctx, id, hash, value); err != nil {
			return err
		}
		d.search = nil
	}
	d.awaitingFile = false
	return a.telegram.Send(ctx, id, a.modeNotice()+"Резюме обработано и сохранено в профиле.", nil)
}

func (a *App) showProfile(ctx context.Context, id int64) error {
	p, err := a.store.Profile(ctx, id)
	if err != nil {
		return err
	}
	text := "Профиль\n" + criteriaText(p.Criteria)
	if p.Query != "" {
		text += "\nВаш запрос: " + llm.LimitText(p.Query, 650)
	}
	if p.Resume == nil {
		text += "\nРезюме: отсутствует"
	} else {
		text += "\nРезюме: обработано"
		if p.Resume.Position != "" {
			text += "\nСпециальность в резюме: " + p.Resume.Position
		}
		if len(p.Resume.Skills) > 0 {
			text += "\nНавыки из резюме: " + llm.LimitText(strings.Join(p.Resume.Skills, ", "), 400)
		}
	}
	return a.telegram.Send(ctx, id, text+"\nУведомления: "+subscriptionText(p), telegram.Keyboard{
		{{Text: "Изменить критерии", Data: "criteria"}, {Text: "Резюме", Data: "resume"}},
		{{Text: "Уведомления", Data: "subscriptions"}, {Text: "Удалить данные", Data: "delete"}},
	})
}

func (a *App) subscriptions(ctx context.Context, id int64) error {
	p, err := a.store.Profile(ctx, id)
	if err != nil {
		return err
	}
	button := telegram.Button{Text: "Включить", Data: "subscriptions:on"}
	if p.SubscribedAt != nil {
		button = telegram.Button{Text: "Отключить", Data: "subscriptions:off"}
	}
	return a.telegram.Send(ctx, id, "Уведомления: "+subscriptionText(p), telegram.Keyboard{{button}})
}

func subscriptionText(p model.Profile) string {
	if p.SubscribedAt != nil {
		return "включены"
	}
	return "отключены"
}

func (a *App) deleteOffer(ctx context.Context, id int64) error {
	d := a.state(id)
	d.awaitingFile = false
	d.deleteToken = a.token()
	return a.telegram.Send(ctx, id, "Удалить сохранённые критерии, резюме, оценки и историю уведомлений из JobBot?",
		telegram.Keyboard{{{Text: "Удалить данные", Data: "delete:confirm:" + d.deleteToken},
			{Text: "Отмена", Data: "delete:cancel"}}})
}

func (a *App) modeNotice() string {
	switch a.config.Mode {
	case "demo":
		return "Демонстрационный каталог.\n\n"
	case "demo-offline":
		return "Демонстрационный каталог. Учебная оценка без OpenRouter.\n\n"
	default:
		return ""
	}
}
