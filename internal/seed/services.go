package seed

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// bankServices are the catalog rows that pay in a general category only when
// the purchase goes through a service: the bank's own («Альфа-Тревел»), or a
// way of paying it names («Супермаркеты по QR»). They stay without a canonical,
// which would rank them as if they paid anywhere.
var bankServices = []struct {
	bank, title string
	slugs       []string
}{
	{"Альфа-Банк", "Альфа-Тревел", []string{"travel", "avia-tickets", "rail-tickets", "hotels"}},
	{"Альфа-Банк", "Авиа в Тревел", []string{"travel", "avia-tickets"}},
	{"Альфа-Банк", "Отели в Тревел", []string{"travel", "hotels"}},
	{"Альфа-Банк", "Ж/Д в Тревел", []string{"travel", "rail-tickets"}},
	{"Альфа-Банк", "Альфа-Заправки", []string{"gas-stations"}},
	{"Альфа-Банк", "Альфа-Афиша", []string{"entertainment", "cinema", "culture"}},
	{"Альфа-Банк", "Альфа-Подписки", []string{"subscriptions"}},
	{"Альфа-Банк", "Альфа-Маркет", []string{"marketplaces"}},
	{"Альфа-Банк", "Коммунальные услуги", []string{"utilities"}},
	{"Альфа-Банк", "Штрафы ГАИ", []string{"fines"}},
	{"ВТБ", "ВТБ Путешествия", []string{"travel", "avia-tickets", "rail-tickets"}},
	{"ВТБ", "Авиа и ж/д в ВТБ Путешествиях", []string{"travel", "avia-tickets", "rail-tickets"}},
	{"ВТБ", "Ж/д в ВТБ Путешествиях", []string{"travel", "rail-tickets"}},
	{"ВТБ", "ВТБ Афиша", []string{"entertainment", "cinema", "culture"}},
	{"ВТБ", "ВТБ Шопинг", []string{"marketplaces"}},
	{"ВТБ", "ЖКУ в ВТБ-Онлайн", []string{"utilities"}},
	{"ВТБ", "Оплата ЖКУ в ВТБ-Онлайн", []string{"utilities"}},
	{"ВТБ", "Оплата сотовой связи в ВТБ-Онлайн", []string{"telecom"}},
	{"ВТБ", "Игровые сервисы", []string{"digital-goods"}},
	{"Т-Банк", "Топливо в Городе", []string{"gas-stations"}},
	{"Т-Банк", "Супермаркеты в Городе", []string{"supermarkets"}},
	{"Т-Банк", "Автосервисы в Городе", []string{"auto-services"}},
	{"Т-Банк", "Шопинг в Городе", []string{"marketplaces"}},
	{"Т-Банк", "Афиша в Городе", []string{"entertainment", "cinema", "culture"}},
	{"Т-Банк", "Т-Страхование", []string{"insurance"}},
	{"Т-Банк", "PREMIER в Т-Банке", []string{"online-cinema", "subscriptions"}},
	{"Т-Банк", "Поезда в Т-Банк Путешествиях", []string{"travel", "rail-tickets"}},
	{"Т-Банк", "Отели в Т-Банк Путешествиях", []string{"travel", "hotels"}},
	{"Т-Банк", "Красота и бытовая химия в Шопинге", []string{"beauty", "cosmetics"}},
	{"Т-Банк", "Красота в Шопинге", []string{"beauty", "cosmetics"}},
	{"Т-Банк", "Подписка MyBook в Т-Банке", []string{"subscriptions"}},
	{"Т-Банк", "Курсы Т—Ж", []string{"education"}},
	{"СберБанк", "СпасибоТревел", []string{"travel", "avia-tickets", "rail-tickets", "hotels", "travel-agencies"}},
	{"СберБанк", "Авиа на СпасибоТревел", []string{"travel", "avia-tickets"}},
	{"СберБанк", "ЖД на СпасибоТревел", []string{"travel", "rail-tickets"}},
	{"СберБанк", "Отели на СпасибоТревел", []string{"travel", "hotels"}},
	{"СберБанк", "Туры на СпасибоТревел", []string{"travel", "travel-agencies"}},
	{"СберБанк", "ЖКХ в СберБанк Онлайн", []string{"utilities"}},
	{"СберБанк", "Маркетплейс ОСАГО", []string{"insurance"}},
	{"МКБ", "МКБ Путешествия", []string{"travel", "avia-tickets", "rail-tickets", "hotels"}},
	{"Ozon Банк", "Отели на Туту", []string{"travel", "hotels"}},
	{"Ozon Банк", "Авиабилеты на Туту", []string{"travel", "avia-tickets"}},
	{"Яндекс Пэй", "Яндекс Заправки", []string{"gas-stations"}},
	{"Яндекс Пэй", "Яндекс Такси", []string{"taxi"}},
	{"Яндекс Пэй", "Яндекс Путешествия", []string{"travel", "avia-tickets", "rail-tickets", "hotels"}},
	{"Яндекс Пэй", "Яндекс Афиша", []string{"entertainment", "cinema", "culture"}},
	{"Яндекс Пэй", "Яндекс Музыка", []string{"music", "subscriptions"}},
	{"Яндекс Пэй", "Кинопоиск", []string{"online-cinema", "subscriptions"}},
	{"Яндекс Пэй", "ОСАГО", []string{"insurance"}},
	{"Яндекс Пэй", "КАСКО", []string{"insurance"}},
	{"МТС Деньги", "Билеты в кино на МТС Live", []string{"cinema"}},
	{"МТС Деньги", "МТС Все страховки", []string{"insurance"}},
	{"МТС Деньги", "Супермаркеты по QR", []string{"supermarkets"}},
	{"МТС Деньги", "Фастфуд и рестораны по QR", []string{"fastfood", "restaurants"}},
	{"МТС Деньги", "Транспорт по QR", []string{"transport"}},
	{"МТС Деньги", "KION", []string{"online-cinema", "subscriptions"}},
	{"МТС Деньги", "МТС Music", []string{"music", "subscriptions"}},
}

func seedBankServices(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from bank_service`); err != nil {
			return fmt.Errorf("seed bank services: %w", err)
		}
		for _, v := range bankServices {
			tag, err := tx.Exec(ctx, `
				insert into bank_service (bank_category_id, canonical_category_id)
				select bc.id, cc.id
				from bank_category bc
				         join bank b on b.id = bc.bank_id
				         join canonical_category cc on cc.slug = any ($3)
				where b.name = $1 and bc.title = $2 and bc.created_by is null`, v.bank, v.title, v.slugs)
			if err != nil {
				return fmt.Errorf("seed bank service %s/%s: %w", v.bank, v.title, err)
			}
			if int(tag.RowsAffected()) != len(v.slugs) {
				return fmt.Errorf("seed bank service %s/%s: %d of %d categories linked", v.bank, v.title, tag.RowsAffected(), len(v.slugs))
			}
		}
		return nil
	})
}
