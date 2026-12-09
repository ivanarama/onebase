package configcheck

import (
	"path/filepath"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/scheduler"
)

// StartupIssues — на чём `onebase run` откажется стартовать с конфигурацией из
// каталога dir, помимо загрузки метаданных и миграции схемы (их check и deploy
// проходят сами):
//   - config/app.yaml не разбирается (project.LoadConfig);
//   - роль roles/*.yaml не разбирается (auth.LoadRolesYAML);
//   - регламентные задания не принимает планировщик: задание без имени или
//     два задания с одним именем (имена сравниваются без учёта регистра).
//
// Одна функция для check и deploy (#2874): deploy не публикует конфигурацию,
// с которой сервер не поднимется, а check называет то же самое заранее. Здесь
// те же вызовы, что делает сервер при старте, а не пересказ его правил: роли
// разбирает auth.LoadRolesYAML, задания проверяет пустой планировщик тем же
// ValidateProjectJobs, которым их проверяет горячая перезагрузка. Новая
// причина отказа при старте добавляется сюда — и попадает в оба места.
//
// Окружение сервера (секреты S3, ONEBASE_ENV демо-режима, адрес и порт) здесь
// не проверяется: на машине, где выполняют check и deploy, его может не быть.
func StartupIssues(dir string, jobs []*metadata.ScheduledJob) []Issue {
	var issues []Issue
	if _, err := project.LoadConfig(dir); err != nil {
		issues = append(issues, Issue{Message: "config/app.yaml: " + err.Error()})
	}
	if _, err := auth.LoadRolesYAML(filepath.Join(dir, "roles")); err != nil {
		issues = append(issues, Issue{Message: "roles: " + err.Error()})
	}
	if err := scheduler.New(nil, nil, nil).ValidateProjectJobs(jobs); err != nil {
		issues = append(issues, Issue{
			Kind:         "Регламентное задание",
			Code:         "scheduled.rejected",
			Message:      "регламентные задания: " + err.Error(),
			SuggestedFix: "Дайте каждому заданию в scheduled/*.yaml своё имя (name); имена сравниваются без учёта регистра.",
		})
	}
	return issues
}
