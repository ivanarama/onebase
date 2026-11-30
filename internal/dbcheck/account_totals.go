package dbcheck

// Проверка итогов регистра бухгалтерии (стык планов 114 и 80).
//
// totalsCheck сверяет итоги регистров НАКОПЛЕНИЯ, но кэш итогов бухрегистра
// (итоги_акк_*) он не покрывал вовсе — а Остатки()/Обороты() бухрегистра теперь
// читают именно его, так что разъехавшийся кэш даёт неверную отчётность молча
// (#613). Здесь — парная проверка с той же семантикой и тем же средством
// починки (RecalcAccountRegisterTotals).

import (
	"context"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/ivantit66/onebase/internal/metadata"
)

type accountTotalsCheck struct{}

func (accountTotalsCheck) Name() string  { return "account-totals" }
func (accountTotalsCheck) Title() string { return "Итоги регистра бухгалтерии" }
func (accountTotalsCheck) CanFix() bool  { return true }

// Дебетовый и кредитовый обороты сверяются каждый со своей стороной проводок.
// У забалансовой проводки ресурс входит только в оборот заполненной стороны.
func (c accountTotalsCheck) Run(ctx context.Context, env *Env) Result {
	res := Result{Check: c.Name(), Title: c.Title(), Severity: SeverityOK}
	checked := 0
	for _, ar := range env.AccountRegisters {
		if !ar.TotalsUsable() {
			continue
		}
		src := metadata.AccountRegTableName(ar.Name)
		totals := metadata.AccountRegTotalsTableName(ar.Name)
		if !env.DB.HasTable(ctx, src) || !env.DB.HasTable(ctx, totals) {
			continue
		}
		for _, r := range ar.Resources {
			checked++
			// Сырая колонка ресурса на SQLite — TEXT, поэтому CAST обязателен по
			// обе стороны сверки (тот же приём, что в totalsCheck).
			col := metadata.ColumnName(r)
			moveExpr := "SUM(CAST(" + quoteIdent(col) + " AS NUMERIC))"
			// Колонки оборотов в итогах — <ресурс>_дт и <ресурс>_кт (зеркалят
			// storage.accountTotalsDebitCol/CreditCol).
			debitExpr := "SUM(CAST(" + quoteIdent(col+"_дт") + " AS NUMERIC))"
			creditExpr := "SUM(CAST(" + quoteIdent(col+"_кт") + " AS NUMERIC))"

			// Оба источника читаем в одном снимке: проведение может идти одновременно.
			q := "SELECT m.dt, m.kt, t.dt, t.kt FROM (SELECT " +
				"CAST(COALESCE(" + moveExpr + " FILTER (WHERE счётдт IS NOT NULL),0) AS TEXT) AS dt, " +
				"CAST(COALESCE(" + moveExpr + " FILTER (WHERE счёткт IS NOT NULL),0) AS TEXT) AS kt FROM " + quoteIdent(src) +
				") m CROSS JOIN (SELECT CAST(COALESCE(" + debitExpr + ",0) AS TEXT) AS dt, " +
				"CAST(COALESCE(" + creditExpr + ",0) AS TEXT) AS kt FROM " + quoteIdent(totals) + ") t"
			var moveDebit, moveCredit, debit, credit decimal.Decimal
			if err := env.DB.QueryRow(ctx, q).Scan(&moveDebit, &moveCredit, &debit, &credit); err != nil {
				return failed(c, fmt.Errorf("%s.%s: сверка оборотов: %w", ar.Name, r.Name, err))
			}
			if moveDebit.Equal(debit) && moveCredit.Equal(credit) {
				continue
			}
			res.Findings = append(res.Findings, Finding{
				Object: ar.Name + "." + r.Name,
				Detail: fmt.Sprintf("проводки Дт %s / Кт %s, итоги Дт %s / Кт %s",
					moveDebit.String(), moveCredit.String(), debit.String(), credit.String()),
			})
		}
	}
	if len(res.Findings) == 0 {
		return ok(c, fmt.Sprintf("проверено ресурсов: %d, итоги сходятся с проводками", checked))
	}
	res.Severity = SeverityError
	res.Summary = fmt.Sprintf("итоги бухрегистра расходятся с проводками: %d ресурс(ов)", len(res.Findings))
	res.FixHint = "onebase doctor --fix account-totals (то же делает onebase recalc-totals)"
	return res
}

func (c accountTotalsCheck) Fix(ctx context.Context, env *Env, res Result) (int, error) {
	// Пересчитываем только бухрегистры с находками — полный пересчёт по всей
	// базе просить незачем (та же логика, что у totalsCheck).
	broken := map[string]bool{}
	for _, f := range res.Findings {
		broken[strings.ToLower(strings.SplitN(f.Object, ".", 2)[0])] = true
	}
	fixed := 0
	for _, ar := range env.AccountRegisters {
		if !ar.TotalsUsable() || !broken[strings.ToLower(ar.Name)] {
			continue
		}
		if err := env.DB.RecalcAccountRegisterTotals(ctx, ar); err != nil {
			return fixed, fmt.Errorf("пересчёт итогов бухрегистра %s: %w", ar.Name, err)
		}
		fixed++
	}
	return fixed, nil
}
