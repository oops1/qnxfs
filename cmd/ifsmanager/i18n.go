package main

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/oops1/headless-gui/v4/widget"
)

// Lang — язык интерфейса.
type Lang int32

const (
	LangRU Lang = iota
	LangEN
)

var curLang atomic.Int32

// CurrentLang — текущий язык интерфейса.
func CurrentLang() Lang { return Lang(curLang.Load()) }

// Code — код языка для конфига и флага.
func (l Lang) Code() string {
	if l == LangEN {
		return "en"
	}
	return "ru"
}

// ParseLang разбирает "ru"/"en" и теги вида "ru-RU".
func ParseLang(s string) (Lang, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case s == "ru" || strings.HasPrefix(s, "ru-") || strings.HasPrefix(s, "ru_"):
		return LangRU, true
	case s == "en" || strings.HasPrefix(s, "en-") || strings.HasPrefix(s, "en_"):
		return LangEN, true
	}
	return LangRU, false
}

// LangFromSystem: русский для русской ОС, иначе английский.
func LangFromSystem(tags []string) Lang {
	if len(tags) > 0 {
		if l, ok := ParseLang(tags[0]); ok && l == LangRU {
			return LangRU
		}
	}
	return LangEN
}

// SetLang переключает язык приложения и движка.
func SetLang(l Lang) {
	curLang.Store(int32(l))
	widget.SetLanguage(strings.ToUpper(l.Code()))
}

// T — строка по ключу на текущем языке.
func T(key string) string {
	s, ok := texts[key]
	if !ok {
		return key
	}
	return s[CurrentLang()]
}

// Tf — T с подстановкой как в fmt.Sprintf.
func Tf(key string, args ...any) string { return fmt.Sprintf(T(key), args...) }

// Errf — ошибка с локализованным шаблоном (%w допустим).
func Errf(key string, args ...any) error { return fmt.Errorf(T(key), args...) }

// texts: ключ → {русский, английский}.
var texts = map[string][2]string{
	"app.name": {"IFS Manager", "IFS Manager"},

	"menu.file":      {"Файл", "File"},
	"menu.edit":      {"Правка", "Edit"},
	"menu.extract":   {"Извлечение", "Extract"},
	"menu.image":     {"Образ", "Image"},
	"menu.view":      {"Вид", "View"},
	"menu.theme":     {"Тема", "Theme"},
	"menu.lang":      {"Язык", "Language"},
	"menu.noImage":   {"Образ не открыт", "No image open"},
	"menu.bareImage": {"Голый imagefs — один образ", "Bare imagefs — single image"},
	"menu.efsImage":  {"Флеш-образ EFS — один образ", "EFS flash image — single image"},
	"menu.help":      {"Справка", "Help"},
	"cmd.about":      {"О программе", "About"},
	"about.title":    {"О программе IFS Manager", "About IFS Manager"},
	"theme.system":   {"Системная", "System"},
	"theme.light":    {"Светлая", "Light"},
	"theme.dark":     {"Тёмная", "Dark"},
	"lang.ru":        {"Русский", "Русский"},
	"lang.en":        {"English", "English"},

	"cmd.open":       {"Открыть образ…", "Open image…"},
	"cmd.save":       {"Сохранить", "Save"},
	"cmd.saveAs":     {"Сохранить как…", "Save as…"},
	"cmd.imageProps": {"Свойства образа", "Image properties"},
	"cmd.entryProps": {"Свойства файла", "File properties"},
	"cmd.exit":       {"Выход", "Exit"},
	"cmd.replace":    {"Заменить файл…", "Replace file…"},
	"cmd.delete":     {"Удалить…", "Delete…"},
	"cmd.deleteDir":  {"Удалить каталог…", "Delete folder…"},
	"cmd.view":       {"Просмотреть", "View"},
	"cmd.openDir":    {"Открыть", "Open"},
	"cmd.extract":    {"Извлечь файл…", "Extract file…"},
	"cmd.extractAll": {"Извлечь всё…", "Extract all…"},

	"tb.open":        {"Открыть", "Open"},
	"tb.save":        {"Сохранить", "Save"},
	"tb.view":        {"Просмотр", "View"},
	"tb.extract":     {"Извлечь", "Extract"},
	"tb.extractAll":  {"Извлечь всё", "Extract all"},
	"tb.replace":     {"Заменить", "Replace"},
	"tb.delete":      {"Удалить", "Delete"},
	"tb.props":       {"Образ", "Image"},
	"tb.saveAs":      {"Сохранить как", "Save as"},
	"tb.info":        {"Свойства", "Info"},
	"tip.info":       {"Свойства файла (Alt+Enter)", "File properties (Alt+Enter)"},
	"welcome.title":  {"Откройте образ QNX IFS или EFS", "Open a QNX IFS or EFS image"},
	"welcome.open":   {"Открыть образ…", "Open image…"},
	"welcome.hint":   {"или перетащите файл в окно", "or drop a file onto the window"},
	"welcome.recent": {"Недавние файлы", "Recent files"},
	"tb.up":          {"Вверх", "Up"},

	"tip.open":       {"Открыть образ (Ctrl+O)", "Open image (Ctrl+O)"},
	"tip.save":       {"Сохранить файл (Ctrl+S)", "Save file (Ctrl+S)"},
	"tip.saveAs":     {"Сохранить как… (Ctrl+Shift+S)", "Save as… (Ctrl+Shift+S)"},
	"tip.view":       {"Просмотреть файл (Enter)", "View file (Enter)"},
	"tip.extract":    {"Извлечь файл (Ctrl+E)", "Extract file (Ctrl+E)"},
	"tip.extractAll": {"Извлечь всё дерево (Ctrl+Shift+E)", "Extract the whole tree (Ctrl+Shift+E)"},
	"tip.replace":    {"Заменить содержимое файла (Ctrl+R)", "Replace file contents (Ctrl+R)"},
	"tip.delete":     {"Удалить запись (Del)", "Delete entry (Del)"},
	"tip.props":      {"Свойства образа (Ctrl+I)", "Image properties (Ctrl+I)"},
	"tip.up":         {"На уровень вверх (Backspace)", "Up one level (Backspace)"},
	"tip.imageSel":   {"Образ в файле: в нём несколько загрузочных образов", "Image in the file: it holds several bootable images"},

	"col.name":       {"Имя", "Name"},
	"col.type":       {"Тип", "Type"},
	"col.size":       {"Размер", "Size"},
	"col.mode":       {"Права", "Mode"},
	"col.owner":      {"UID/GID", "UID/GID"},
	"col.mtime":      {"Изменён", "Modified"},
	"col.offset":     {"Смещение", "Offset"},
	"col.inode":      {"Inode", "Inode"},
	"col.extents":    {"Экстенты", "Extents"},
	"col.first":      {"Первый", "First"},
	"col.param":      {"Параметр", "Property"},
	"col.value":      {"Значение", "Value"},
	"grid.empty":     {"Каталог пуст", "Folder is empty"},
	"row.items":      {"%d эл.", "%d items"},
	"row.up":         {"Вверх", "Up"},
	"row.compressed": {", сжат", ", compressed"},

	"kind.dir":     {"Каталог", "Folder"},
	"kind.file":    {"Файл", "File"},
	"kind.symlink": {"Ссылка", "Symlink"},
	"kind.char":    {"Симв. устройство", "Char device"},
	"kind.block":   {"Блочн. устройство", "Block device"},
	"kind.fifo":    {"FIFO", "FIFO"},
	"kind.named":   {"Именованный", "Named special"},
	"kind.socket":  {"Сокет", "Socket"},
	"kind.unknown": {"Неизвестно", "Unknown"},
	"type.exec":    {"Программа", "Program"},
	"type.lib":     {"Библиотека", "Library"},
	"type.script":  {"Сценарий", "Script"},
	"type.text":    {"Текст", "Text"},
	"type.boot":    {"Загрузочный", "Boot file"},

	"unit.B":   {"Б", "B"},
	"unit.KiB": {"КиБ", "KiB"},
	"unit.MiB": {"МиБ", "MiB"},
	"unit.GiB": {"ГиБ", "GiB"},
	"bytes":    {"%s байт", "%s bytes"},
	"yes":      {"да", "yes"},
	"no":       {"нет", "no"},

	"st.hint":       {"Откройте образ: Ctrl+O или перетащите файл в окно", "Open an image: Ctrl+O or drop a file onto the window"},
	"st.bare":       {"голый imagefs", "bare imagefs"},
	"st.comp":       {"сжатие: %s", "compression: %s"},
	"st.entries":    {"записей: %d", "entries: %d"},
	"st.imgSum":     {"КС образа: %s", "image checksum: %s"},
	"st.startupSum": {"КС startup: %s", "startup checksum: %s"},
	"st.demo":       {"демо-образ", "demo image"},
	"st.imageN":     {"образ %d/%d", "image %d/%d"},
	"st.readOnly":   {"только чтение", "read-only"},
	"st.modified":   {"ИЗМЕНЁН", "MODIFIED"},
	"st.units":      {"блоки %s × %d (запасных %d)", "units %s × %d (spare %d)"},
	"st.space":      {"занято %s, свободно %s", "used %s, free %s"},
	"st.mount":      {"монтируется в %s", "mounted at %s"},
	"sum.none":      {"нет", "none"},
	"sum.ok":        {"верна", "valid"},
	"sum.bad":       {"НЕВЕРНА", "INVALID"},
	"sum.noData":    {"нет данных", "no data"},
	"sum.detail":    {"хранится 0x%08X, вычислена 0x%08X — %s", "stored 0x%08X, computed 0x%08X — %s"},

	"slack.computing": {"запас: считается…", "free: computing…"},
	"slack.eof":       {"запас: до конца файла", "free: up to end of file"},
	"slack.short":     {"НЕ ХВАТАЕТ: %s", "SHORT BY: %s"},
	"slack.free":      {"запас: %s", "free: %s"},

	"msg.wait":        {"Подождите: операция ещё выполняется", "Please wait: an operation is still running"},
	"msg.openFirst":   {"Сначала откройте образ.", "Open an image first."},
	"msg.selectFile":  {"Выберите файл в списке.", "Select a file in the list."},
	"msg.selectEntry": {"Выберите запись в списке.", "Select an entry in the list."},
	"msg.opening":     {"Открытие %s…", "Opening %s…"},
	"msg.saving":      {"Сохранение %s…", "Saving %s…"},
	"msg.extracting":  {"Извлечение в %s…", "Extracting to %s…"},
	"msg.switching":   {"Переключение на образ %d…", "Switching to image %d…"},
	"msg.opened":      {"Открыт: %s", "Opened: %s"},
	"msg.saved":       {"Сохранено: %s", "Saved: %s"},
	"msg.backup":      {" (копия: %s)", " (backup: %s)"},
	"msg.extracted":   {"Извлечён %s (%s)", "Extracted %s (%s)"},
	"msg.extractedN":  {"Извлечено %d файлов в %s", "Extracted %d files to %s"},
	"msg.deleted":     {"Удалено: %d (%s)", "Deleted: %d (%s)"},
	"msg.imageOpened": {"Открыт образ %d из %d", "Opened image %d of %d"},
	"msg.synthetic":   {"%s — каталог без собственной записи в образе", "%s — folder without its own entry in the image"},

	"err.open":          {"Не удалось открыть «%s».", "Cannot open “%s”."},
	"err.readOnly":      {"Образ открыт только для чтения.\n%s", "The image is open read-only.\n%s"},
	"err.save":          {"Не удалось сохранить «%s».", "Cannot save “%s”."},
	"err.saveRefused":   {"Сохранение отменено, файл не записан.", "Saving cancelled, the file was not written."},
	"err.readBack":      {"файл записан, но не читается обратно: %w", "file written but cannot be read back: %w"},
	"err.read":          {"Не удалось прочитать файл.", "Cannot read the file."},
	"err.write":         {"Не удалось записать файл.", "Cannot write the file."},
	"err.extract":       {"Извлечение не удалось.", "Extraction failed."},
	"err.delete":        {"Не удалось удалить «%s».", "Cannot delete “%s”."},
	"err.replace":       {"Не удалось заменить «%s».", "Cannot replace “%s”."},
	"err.tooLarge":      {"новое содержимое не помещается в образ: %w", "new contents do not fit into the image: %w"},
	"err.switchNoSpace": {"Переключение отменено: правки текущего образа не помещаются.", "Switch cancelled: edits of the current image do not fit."},
	"err.switch":        {"Не удалось открыть образ %d.", "Cannot open image %d."},
	"err.noView":        {"редактор не вернул образ", "the editor returned no image"},
	"err.editorPanic":   {"сбой редактора: %v", "editor failure: %v"},
	"err.rescan":        {"образ %d не найден после пересканирования", "image %d not found after rescanning"},
	"err.ro":            {"образ открыт только для чтения: %w", "the image is open read-only: %w"},
	"err.outside":       {"%s: содержимое за пределами образа", "%s: contents lie outside the image"},
	"err.noOwn":         {"%s: у каталога нет собственной записи", "%s: the folder has no entry of its own"},
	"err.unsafe":        {"небезопасный путь", "unsafe path"},
	"err.abs":           {"%w: абсолютный путь %q", "%w: absolute path %q"},
	"err.drive":         {"%w: буква диска в %q", "%w: drive letter in %q"},
	"err.dotdot":        {"%w: «..» в %q", "%w: “..” in %q"},

	"ask.save":       {"Сохранить изменения в «%s»?\nНесохранённые изменения будут потеряны.", "Save changes to “%s”?\nUnsaved changes will be lost."},
	"dlg.saveAs":     {"Сохранить образ как", "Save image as"},
	"dlg.extract":    {"Извлечь файл", "Extract file"},
	"dlg.extractDir": {"Папка для извлечения", "Folder to extract to"},
	"dlg.replace":    {"Заменить «%s» файлом", "Replace “%s” with a file"},
	"dlg.close":      {"Закрыть", "Close"},
	"filter.all":     {"Все файлы", "All files"},

	"extract.done":     {"Извлечение завершено", "Extraction finished"},
	"extract.doneErr":  {"Извлечение завершено с ошибками", "Extraction finished with errors"},
	"extract.summary":  {"Извлечено файлов: %d (%s), каталогов: %d.\nПропущено ссылок и устройств: %d.", "Files extracted: %d (%s), folders: %d.\nSymlinks and devices skipped: %d."},
	"extract.rejected": {"\nОтклонено небезопасных путей: %d (%s).", "\nUnsafe paths rejected: %d (%s)."},
	"extract.failed":   {"\nОшибок записи: %d; первая: %v", "\nWrite errors: %d; first: %v"},

	"del.title":     {"Удаление", "Delete"},
	"del.file":      {"Удалить «%s»?\nЗапись исчезнет из образа после сохранения.", "Delete “%s”?\nThe entry disappears from the image when saved."},
	"del.emptyDir":  {"Удалить пустой каталог «%s»?", "Delete the empty folder “%s”?"},
	"del.treeTitle": {"Рекурсивное удаление", "Recursive delete"},
	"del.tree":      {"Каталог «%s» содержит записей: %d.\nУдалить его рекурсивно вместе со всем содержимым?", "Folder “%s” holds %d entries.\nDelete it recursively with everything inside?"},

	"rep.inPlace":   {"«%s» заменён на месте: %s → %s байт по смещению %s", "“%s” replaced in place: %s → %s bytes at offset %s"},
	"rep.moved":     {"«%s» перемещён в конец: %s → %s, %s → %s байт", "“%s” moved to the end: %s → %s, %s → %s bytes"},
	"rep.bootTitle": {"Загрузочный файл изменён", "Boot file changed"},
	"rep.boot": {"«%s» — загрузочный файл (boot inode).\nТакие файлы исполняются прямо из образа по своему адресу. Изменённый или перемещённый двоичный файл может сделать образ незагружаемым.\n%s",
		"“%s” is a boot file (boot inode).\nSuch files run straight from the image at their address. A changed or moved binary may make the image unbootable.\n%s"},
	"drop.title": {"Замена файла", "Replace file"},
	"drop.ask":   {"Заменить содержимое «%s» файлом «%s»?", "Replace the contents of “%s” with “%s”?"},

	"nospace.title": {"Образ не помещается", "Image does not fit"},
	"nospace.after": {"После этой правки образ %d длиннее места до следующих данных на %s байт.\nСохранить файл в таком виде нельзя. Отмените правку, открыв файл заново без сохранения, или замените файл содержимым меньшего размера.",
		"After this edit image %d is %s bytes longer than the room before the following data.\nThe file cannot be saved like this. Undo the edit by reopening the file without saving, or replace the file with smaller contents."},
	"nospace.body":   {"\nОбраз вырос и больше не помещается в заполнитель перед следующим образом файла; данные после образа не сдвигаются.", "\nThe image grew and no longer fits into the padding before the next image in the file; data after the image is never shifted."},
	"nospace.short":  {"\nНе хватает %s байт.", "\nShort by %s bytes."},
	"nospace.detail": {"\nПодробно: %s", "\nDetails: %s"},
	"nospace.undo":   {"\nЧтобы отменить правки, откройте файл заново без сохранения, либо замените файл содержимым меньшего размера.", "\nTo undo the edits, reopen the file without saving, or replace the file with smaller contents."},

	"image.label": {"Образ %d — %s, %s, %s", "Image %d — %s, %s, %s"},

	"view.title":   {"Просмотр — %s", "View — %s"},
	"view.text":    {"текст UTF-8", "UTF-8 text"},
	"view.hex":     {"двоичный файл, hex-дамп", "binary file, hex dump"},
	"view.header":  {"%s байт · %s · %s · %s", "%s bytes · %s · %s · %s"},
	"view.offset":  {"смещение %s", "offset %s"},
	"view.extents": {"экстентов %d, первый %s", "%d extents, first %s"},
	"view.packed":  {", сжат в %s байт", ", compressed to %s bytes"},
	"prev.empty":   {"Файл пуст.", "The file is empty."},
	"prev.textCut": {"Показаны первые %s из %s байт.", "Showing the first %s of %s bytes."},
	"prev.hexCut":  {"Показаны первые 64 КиБ из %s байт.", "Showing the first 64 KiB of %s bytes."},

	"props.title":     {"Свойства образа — %s", "Image properties — %s"},
	"eprops.title":    {"Свойства — %s", "Properties — %s"},
	"sec.file":        {"Файл", "File"},
	"sec.images":      {"Образы в файле (%d)", "Images in the file (%d)"},
	"sec.size":        {"Размер активного образа", "Size of the active image"},
	"sec.startup":     {"Заголовок startup", "Startup header"},
	"sec.imagefs":     {"Заголовок imagefs", "Imagefs header"},
	"sec.entry":       {"Запись", "Entry"},
	"sec.content":     {"Содержимое", "Contents"},
	"p.path":          {"Путь", "Path"},
	"p.builtinDemo":   {"встроенный демо-образ", "built-in demo image"},
	"p.fileSize":      {"Размер файла", "File size"},
	"p.entries":       {"Записей", "Entries"},
	"p.omitted":       {"Пропущено записей с inode 0", "Entries skipped with inode 0"},
	"p.state":         {"Состояние", "State"},
	"p.dirty":         {"изменён, не сохранён (суммы пересчитаются при сохранении)", "modified, not saved (checksums are recomputed on save)"},
	"p.imageN":        {"Образ %d", "Image %d"},
	"p.current":       {" — открыт", " — open"},
	"p.imageLine":     {"%s…%s, %s, хранится %s байт, заполнитель после: %s байт", "%s…%s, %s, stored %s bytes, padding after: %s bytes"},
	"p.storedOrig":    {"Хранимый размер исходно", "Stored size originally"},
	"p.storedNow":     {"Хранимый размер сейчас", "Stored size now"},
	"p.storedDelta":   {"%s байт (%+d)", "%s bytes (%+d)"},
	"p.error":         {"ошибка: %s", "error: %s"},
	"p.slack":         {"Запас для роста", "Room to grow"},
	"p.slackEOF":      {"не ограничен: образ в конце файла", "unlimited: the image ends the file"},
	"p.slackShort":    {"НЕ ХВАТАЕТ %s байт", "SHORT BY %s bytes"},
	"p.reused":        {"Блоков сжатия переиспользовано", "Compressed chunks reused"},
	"p.reusedN":       {"%d из %d", "%d of %d"},
	"p.na":            {"не применимо", "not applicable"},
	"p.present":       {"Наличие", "Present"},
	"p.noStartup":     {"нет — голый imagefs", "no — bare imagefs"},
	"p.offset":        {"Смещение в файле", "Offset in file"},
	"p.machine":       {"Машина", "Machine"},
	"p.endian":        {"Порядок байтов", "Byte order"},
	"p.comp":          {"Сжатие", "Compression"},
	"p.flags1":        {"Флаги flags1", "flags1"},
	"p.hdrSize":       {"Размер заголовка", "Header size"},
	"p.startupSum":    {"Контрольная сумма startup", "Startup checksum"},
	"p.hdrOffset":     {"Смещение заголовка", "Header offset"},
	"p.mount":         {"Точка монтирования", "Mount point"},
	"p.flags":         {"Флаги", "Flags"},
	"p.gzip":          {"Сжатие в gzip-обёртке", "Gzip-framed compression"},
	"p.imageSum":      {"Контрольная сумма образа", "Image checksum"},
	"p.type":          {"Тип", "Type"},
	"p.size":          {"Размер", "Size"},
	"p.dataOffset":    {"Смещение данных", "Data offset"},
	"p.mode":          {"Права", "Mode"},
	"p.owner":         {"Владелец (UID/GID)", "Owner (UID/GID)"},
	"p.mtime":         {"Изменён", "Modified"},
	"p.inode":         {"Inode", "Inode"},
	"p.inodeLine":     {"%d (в записи 0x%08X, флаги 0x%X)", "%d (raw 0x%08X, flags 0x%X)"},
	"p.detected":      {"Распознано", "Detected"},
	"p.boot":          {"Загрузочный файл", "Boot file"},
	"p.target":        {"Цель ссылки", "Link target"},
	"p.device":        {"Устройство (major, minor)", "Device (major, minor)"},
	"p.children":      {"Элементов", "Items"},
	"p.ownEntry":      {"Собственная запись", "Own entry"},
	"p.noOwnEntry":    {"нет: каталог выведен из путей файлов", "no: folder derived from file paths"},
	"p.ctime":         {"Создан (ctime)", "Created (ctime)"},
	"sec.efsStore":    {"Хранение во флеш", "Flash storage"},
	"p.format":        {"Формат", "Format"},
	"p.efsOmitted":    {"Пропущено нечитаемых записей", "Unreadable entries skipped"},
	"p.trailing":      {"Хвост после последнего целого блока", "Trailing bytes after the last whole unit"},
	"sec.efsBoot":     {"Загрузочная запись", "Boot record"},
	"p.revision":      {"Версия формата", "Format revision"},
	"p.unitSize":      {"Размер блока стирания", "Erase unit size"},
	"p.unitTotal":     {"Блоков всего", "Units in total"},
	"p.unitTotalLine": {"%d по записи, %d в файле", "%d per record, %d in the file"},
	"p.unitSpare":     {"Запасных блоков по записи", "Spare units per record"},
	"p.unitIndex":     {"Номер первого блока", "First unit index"},
	"p.align":         {"Выравнивание текста", "Text alignment"},
	"p.alignLine":     {"%d байт (2^%d)", "%d bytes (2^%d)"},
	"p.root":          {"Указатель корня", "Root pointer"},
	"sec.efsUnits":    {"Блоки стирания", "Erase units"},
	"p.unitsData":     {"С данными", "Data"},
	"p.unitsSpare":    {"Запасные", "Spare"},
	"p.unitsErased":   {"Стёртые", "Erased"},
	"p.unitsInvalid":  {"Нераспознанные", "Invalid"},
	"p.eraseCount":    {"Счётчик стираний", "Erase count"},
	"p.minMax":        {"от %d до %d", "%d to %d"},
	"p.logical":       {"Логические номера", "Logical numbers"},
	"p.logicalLine":   {"%d…%d", "%d…%d"},
	"p.duplicates":    {"Дубли логических номеров", "Duplicate logical numbers"},
	"sec.efsSpace":    {"Место и экстенты", "Space and extents"},
	"p.used":          {"Занято", "Used"},
	"p.free":          {"Свободно", "Free"},
	"p.reclaimable":   {"Можно вернуть сборкой мусора", "Reclaimable by garbage collection"},
	"p.erasedBytes":   {"В стёртых блоках", "In erased units"},
	"p.storedBytes":   {"Хранится в файлах", "Stored in files"},
	"p.extents":       {"Экстентов", "Extents"},
	"p.extentsLine":   {"%d, живых %d, служебных %d", "%d, live %d, system %d"},
	"p.deleted":       {"Удалённых экстентов", "Deleted extents"},
	"p.superseded":    {"Заменённых экстентов", "Superseded extents"},
	"p.badExtents":    {"Повреждённых и недописанных", "Bad or unwritten extents"},
	"p.orphans":       {"Живых, но недостижимых", "Live but unreachable"},
	"p.kinds":         {"Каталогов / файлов / ссылок / прочих", "Folders / files / links / other"},
	"p.kindsLine":     {"%d / %d / %d / %d", "%d / %d / %d / %d"},
	"p.compressedN":   {"Сжатых файлов", "Compressed files"},
	"sec.efsOmitted":  {"Пропущенные записи (%d)", "Skipped entries (%d)"},
	"p.more":          {"и ещё %d", "and %d more"},
	"p.stored":        {"Хранится", "Stored"},
	"p.unpacked":      {"Без сжатия", "Uncompressed"},
	"p.compKind":      {"Сжатие", "Compression"},
	"p.compLine":      {"%s, блоки по %s байт", "%s, %s-byte blocks"},
	"p.compUnknown":   {"неизвестное (%d)", "unknown (%d)"},
	"p.notCompressed": {"нет", "none"},
	"p.extentN":       {"Экстентов данных", "Data extents"},
	"p.firstExtent":   {"Первый экстент (блок:индекс)", "First extent (unit:index)"},
	"p.firstAt":       {"Первый экстент в файле", "First extent in the file"},
	"p.firstAtLine":   {"смещение %s, %s байт", "offset %s, %s bytes"},
	"p.dirent":        {"Запись каталога (блок:индекс)", "Directory entry (unit:index)"},
	"p.moves":         {"Переносов записи", "Entry moves"},
	"det.elf":         {"ELF %d-бит, %s, %s, %s", "ELF %d-bit, %s, %s, %s"},
	"det.exec":        {"исполняемый", "executable"},
	"det.dyn":         {"разделяемый объект", "shared object"},
	"det.rel":         {"перемещаемый объект", "relocatable object"},
	"det.core":        {"дамп памяти", "core dump"},
	"det.otherType":   {"тип %d", "type %d"},
	"det.machine":     {"машина %d", "machine %d"},
	"det.script":      {"сценарий: %s", "script: %s"},
	"det.text":        {"текст", "text"},
	"det.data":        {"двоичные данные", "binary data"},
	"det.empty":       {"пусто", "empty"},

	"fatal.title": {"IFS Manager — ошибка запуска", "IFS Manager — startup error"},
	"fatal.usage": {"использование: ifsmanager [-lang ru|en] [-theme system|light|dark] [-format auto|ifs|efs] [-log-level L] [-image N] [-shot каталог] [образ]",
		"usage: ifsmanager [-lang ru|en] [-theme system|light|dark] [-format auto|ifs|efs] [-log-level L] [-image N] [-shot dir] [image]"},
	"flag.log":       {"уровень журнала: debug, info, warn, error", "log level: debug, info, warn, error"},
	"flag.shot":      {"отрисовать кадры без окна в PNG и выйти", "render frames without a window into PNG files and exit"},
	"flag.image":     {"номер образа в файле с несколькими образами (с 1)", "image number in a file with several images (from 1)"},
	"flag.theme":     {"тема: system, light, dark", "theme: system, light, dark"},
	"flag.lang":      {"язык: ru, en", "language: ru, en"},
	"flag.format":    {"формат образа: auto, ifs, efs", "image format: auto, ifs, efs"},
	"flag.shotSize":  {"размер кадров -shot, например 1000x640", "size of -shot frames, e.g. 1000x640"},
	"flag.bad":       {"неверные аргументы: %s", "bad arguments: %s"},
	"msg.noChanges":  {"Изменений нет — сохранять нечего.", "No changes — nothing to save."},
	"dlg.openTitle":  {"Открыть образ QNX", "Open QNX image"},
	"filter.qnx":     {"Образы QNX", "QNX images"},
	"filter.ifs":     {"Образы IFS", "IFS images"},
	"filter.efs":     {"Образы EFS", "EFS images"},
	"menu.recent":    {"Недавние файлы", "Recent files"},
	"menu.noRecent":  {"Список пуст", "No recent files"},
	"p.formatEFS":    {"QNX EFS (флеш-файловая система)", "QNX EFS (flash filesystem)"},
	"efs.notFile":    {"это не обычный файл", "this is not a regular file"},
	"err.efsLayout":  {"Расположение экстентов этого файла не поддерживается (например, замещённые экстенты); документ не изменён.", "The extent layout of this file is not supported (e.g. superseded extents); the document is unchanged."},
	"err.efsGeneric": {"Ошибка редактора EFS: %s", "EFS editor error: %s"},
	"about.text": {"IFS Manager — файловый менеджер образов QNX.\n\nОбразы IFS (загрузочные): просмотр, извлечение, замена и удаление файлов, несколько образов в одном файле.\nОбразы EFS (флеш-файловая система): просмотр, извлечение, свойства, замена файлов любого размера и удаление записей. Каждая правка EFS проходит собственную проверку целостности программы; на настоящем устройстве результат не проверялся.",
		"IFS Manager — a file manager for QNX images.\n\nIFS (boot) images: view, extract, replace and delete files, several images in one file.\nEFS (flash filesystem) images: view, extract, properties, replacing files of any size and deleting entries. Every EFS edit passes the program's own consistency check; the result has not been verified on a real device."},
	"msg.efsLocked":       {"Правка этого образа EFS отключена: доступны только просмотр и извлечение.", "Editing this EFS image is disabled: only viewing and extracting are available."},
	"msg.efsReplaced":     {"«%s» заменён: %s → %s байт, экстентов +%d / −%d", "“%s” replaced: %s → %s bytes, extents +%d / −%d"},
	"msg.efsInPlace":      {"«%s» заменён на месте: %s байт", "“%s” replaced in place: %s bytes"},
	"st.efsFree":          {"свободно: %s", "free: %s"},
	"st.eccOK":            {"ECC: верно", "ECC: valid"},
	"st.eccBad":           {"ECC: ошибок %d", "ECC: %d bad"},
	"st.checkOK":          {"проверка: пройдена", "check: passed"},
	"st.checkBad":         {"проверка: НЕ пройдена", "check: FAILED"},
	"sec.efsCheck":        {"Проверка и правка", "Check and editing"},
	"p.heads":             {"Проверено заголовков", "Headers checked"},
	"p.badECC":            {"Заголовков с неверным ECC", "Headers with bad ECC"},
	"p.check":             {"Проверка целостности", "Consistency check"},
	"p.checkOK":           {"пройдена", "passed"},
	"p.editFree":          {"Место для нового содержимого", "Space for new content"},
	"p.editMode":          {"Правка", "Editing"},
	"p.editYes":           {"замена любого размера и удаление; место удалённого не возвращается", "replace of any size and delete; space of deleted data is not reclaimed"},
	"p.editNo":            {"отключена: %v", "disabled: %v"},
	"p.compressed":        {"Сжат", "Compressed"},
	"efs.cautionTitle":    {"Правка образа EFS", "Editing an EFS image"},
	"efs.caution":         {"Каждая правка проверяется собственной проверкой целостности программы, но результат не проверялся на настоящем устройстве. Сохраните резервную копию образа.\nЭто предупреждение показывается один раз за запуск.", "Every edit is verified by the program's own consistency check, but the result has not been verified on a real device. Keep a backup of the image.\nThis warning is shown once per run."},
	"efs.packedNote":      {"Файл сжат: новое содержимое будет записано без сжатия.", "The file is compressed: the new content will be stored uncompressed."},
	"efs.proceed":         {"Продолжить?", "Continue?"},
	"efs.noSpaceTitle":    {"Не хватает места в образе EFS", "Not enough space in the EFS image"},
	"efs.noSpace":         {"Для «%s» нужно ещё %s байт, а свободно %s байт.", "“%s” needs %s more bytes, but only %s bytes are free."},
	"efs.noReclaim":       {"В этой версии место удалённых и укороченных файлов не возвращается. Образ не изменён.", "In this version space of deleted and shrunk files is not reclaimed. The image is unchanged."},
	"err.efsNoSpace":      {"Не хватает места в образе EFS.", "Not enough space in the EFS image."},
	"err.efsInconsistent": {"После правки образ не прошёл проверку целостности; правка отменена, документ не изменён.", "The edited image failed the consistency check; the edit was discarded, the document is unchanged."},
	"err.efsNotEmpty":     {"Каталог не пуст.", "The folder is not empty."},
	"err.efsLocked":       {"правка образа EFS отключена: %v", "editing the EFS image is disabled: %v"},
	"err.efsBadECC":       {"заголовков с неверным ECC: %d", "headers with bad ECC: %d"},
	"err.efsCheck":        {"образ не прошёл проверку целостности: %v", "the image fails the consistency check: %v"},
}
