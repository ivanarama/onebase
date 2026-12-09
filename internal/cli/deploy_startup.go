package cli

import (
	"strings"

	"github.com/ivantit66/onebase/internal/configcheck"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/project"
)

// checkServerStartup — deploy не публикует конфигурацию, с которой сервер не
// поднимется (#2874). Сервер с --config-source database при старте читает из
// опубликованной конфигурации не только метаданные, но и app.yaml, роли и
// регламентные задания. Ошибка в них проходила deploy и обнаруживалась при
// следующем запуске службы — когда прежней рабочей версии уже нет, а с
// --watch роли и вовсе не перечитываются до перезапуска.
//
// Проверяет та же функция, что и check, по каталогу, который deploy выгрузил
// из базы, — тому самому, что прочитает сервер.
func checkServerStartup(proj *project.Project) error {
	issues := configcheck.StartupIssues(proj.Dir, proj.ScheduledJobs)
	if len(issues) == 0 {
		return nil
	}
	reasons := make([]string, len(issues))
	for i, issue := range issues {
		reasons[i] = issue.Message
	}
	return i18nerr.Errorf("сервер не запустится с этой конфигурацией: %s", strings.Join(reasons, "; "))
}
