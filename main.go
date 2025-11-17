package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)

type Link struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	GroupName   string `json:"group_name"`
	IsProtected bool   `json:"is_protected"`
	CreatedAt   string `json:"created_at"`
}

type AuthRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type AuthResponse struct {
	Success     bool     `json:"success"`
	Username    string   `json:"username"`
	FullName    string   `json:"full_name"`
	Groups      []string `json:"groups"`
	Description string   `json:"description"`
}

type UserSession struct {
	Username string   `json:"username"`
	FullName string   `json:"full_name"`
	Groups   []string `json:"groups"`
	IsAdmin  bool     `json:"is_admin"`
}

type DBConfig struct {
	Host     string
	Port     string
	User     string
	Password string
	DBName   string
	SSLMode  string
}

var db *sql.DB
var allowedGroups []string
var adminGroups []string
var dbType string // "postgres" или "sqlite"

func main() {
	// Загрузка .env файла
	err := godotenv.Load()
	if err != nil {
		log.Fatal("Error loading .env file")
	}

	// Загрузка разрешенных групп из .env
	allowedGroups = parseGroupsFromEnv(os.Getenv("ALLOWED_GROUPS"))
	adminGroups = parseGroupsFromEnv(os.Getenv("ADMIN_GROUPS"))

	// Инициализация базы данных
	initDB()
	defer db.Close()

	// Настройка роутера
	router := gin.Default()
	router.LoadHTMLGlob("templates/*")

	// Статические файлы
	router.Static("/static", "./static")

	// Публичные маршруты
	router.GET("/", showLinks)
	router.GET("/login", showLogin)
	router.POST("/login", login)
	router.GET("/logout", logout)

	// Защищенные маршруты
	auth := router.Group("/admin")
	auth.Use(authRequired())
	{
		auth.GET("/", adminDashboard)
		auth.GET("/links", getLinks)
		auth.POST("/links", createLink)
		auth.GET("/links/:id/edit", showEditLinkForm)
		auth.PUT("/links/:id", updateLinkHandler)
		auth.DELETE("/links/:id", deleteLink)
		auth.GET("/groups", getGroups)
	}

	log.Println("=== Сервер запущен на :8080 ===")
	log.Printf("Используемая БД: %s", dbType)
	log.Printf("Разрешенные группы для доступа: %v", allowedGroups)
	log.Printf("Группы администраторов: %v", adminGroups)
	log.Println("=================================")
	router.Run(":8080")
}

// Функция для парсинга групп из .env с поддержкой пробелов
func parseGroupsFromEnv(envValue string) []string {
	if envValue == "" {
		return []string{}
	}

	groups := strings.Split(envValue, ",")

	var result []string
	for _, group := range groups {
		trimmedGroup := strings.TrimSpace(group)
		if trimmedGroup != "" {
			result = append(result, trimmedGroup)
		}
	}
	return result
}

// Проверка конфигурации PostgreSQL
func getPostgresConfig() *DBConfig {
	host := os.Getenv("DB_HOST")
	port := os.Getenv("DB_PORT")
	user := os.Getenv("DB_USER")
	password := os.Getenv("DB_PASSWORD")
	dbname := os.Getenv("DB_NAME")
	sslmode := os.Getenv("DB_SSLMODE")

	if sslmode == "" {
		sslmode = "disable"
	}

	// Проверяем, есть ли все необходимые параметры для PostgreSQL
	if host != "" && port != "" && user != "" && dbname != "" {
		return &DBConfig{
			Host:     host,
			Port:     port,
			User:     user,
			Password: password,
			DBName:   dbname,
			SSLMode:  sslmode,
		}
	}

	return nil
}

// Создание базы данных PostgreSQL если не существует
func createPostgresDatabase(config *DBConfig) error {
	// Подключаемся к postgres базе для создания нужной базы
	connStr := fmt.Sprintf("host=%s port=%s user=%s password=%s sslmode=%s",
		config.Host, config.Port, config.User, config.Password, config.SSLMode)

	adminDb, err := sql.Open("postgres", connStr)
	if err != nil {
		return fmt.Errorf("ошибка подключения к PostgreSQL: %v", err)
	}
	defer adminDb.Close()

	// Проверяем существование базы данных
	var exists bool
	err = adminDb.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", config.DBName).Scan(&exists)
	if err != nil {
		return fmt.Errorf("ошибка проверки существования базы: %v", err)
	}

	if !exists {
		// Создаем базу данных
		_, err = adminDb.Exec(fmt.Sprintf("CREATE DATABASE %s", config.DBName))
		if err != nil {
			return fmt.Errorf("ошибка создания базы данных: %v", err)
		}
		log.Printf("✅ База данных PostgreSQL '%s' создана", config.DBName)
	} else {
		log.Printf("✅ База данных PostgreSQL '%s' уже существует", config.DBName)
	}

	return nil
}

// Создание таблиц в PostgreSQL
func createPostgresTables() error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS links (
			id SERIAL PRIMARY KEY,
			title TEXT NOT NULL,
			url TEXT NOT NULL,
			description TEXT,
			group_name TEXT NOT NULL,
			is_protected BOOLEAN DEFAULT false,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_links_group_name ON links(group_name)`,
		`CREATE INDEX IF NOT EXISTS idx_links_created_at ON links(created_at)`,
	}

	for _, query := range queries {
		_, err := db.Exec(query)
		if err != nil {
			return fmt.Errorf("ошибка создания таблицы: %v, запрос: %s", err, query)
		}
	}

	log.Println("✅ Таблицы PostgreSQL созданы/проверены")
	return nil
}

// Создание таблиц в SQLite
func createSQLiteTables() error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS links (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			url TEXT NOT NULL,
			description TEXT,
			group_name TEXT NOT NULL,
			is_protected BOOLEAN DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_links_group_name ON links(group_name)`,
		`CREATE INDEX IF NOT EXISTS idx_links_created_at ON links(created_at)`,
	}

	for _, query := range queries {
		_, err := db.Exec(query)
		if err != nil {
			return fmt.Errorf("ошибка создания таблицы: %v", err)
		}
	}

	log.Println("✅ Таблицы SQLite созданы/проверены")
	return nil
}

func initDB() {
	var err error

	// Проверяем конфигурацию PostgreSQL
	pgConfig := getPostgresConfig()
	if pgConfig != nil {
		log.Println("🔄 Обнаружена конфигурация PostgreSQL, пытаемся подключиться...")

		// Создаем базу данных если нужно
		err = createPostgresDatabase(pgConfig)
		if err != nil {
			log.Printf("❌ Ошибка создания базы PostgreSQL: %v", err)
			log.Println("🔄 Пробуем использовать SQLite...")
			initSQLite()
			return
		}

		// Подключаемся к PostgreSQL
		connStr := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
			pgConfig.Host, pgConfig.Port, pgConfig.User, pgConfig.Password, pgConfig.DBName, pgConfig.SSLMode)

		db, err = sql.Open("postgres", connStr)
		if err != nil {
			log.Printf("❌ Ошибка подключения к PostgreSQL: %v", err)
			log.Println("🔄 Пробуем использовать SQLite...")
			initSQLite()
			return
		}

		// Проверяем соединение
		err = db.Ping()
		if err != nil {
			log.Printf("❌ Ошибка ping PostgreSQL: %v", err)
			log.Println("🔄 Пробуем использовать SQLite...")
			initSQLite()
			return
		}

		// Создаем таблицы
		err = createPostgresTables()
		if err != nil {
			log.Printf("❌ Ошибка создания таблиц PostgreSQL: %v", err)
			log.Println("🔄 Пробуем использовать SQLite...")
			initSQLite()
			return
		}

		dbType = "postgres"
		log.Println("✅ Успешно подключено к PostgreSQL")

	} else {
		// Используем SQLite
		initSQLite()
	}

	// Создание демо данных
	insertDemoData()
}

func initSQLite() {
	var err error
	os.MkdirAll("database", 0755)

	// Используем modernc.org/sqlite
	db, err = sql.Open("sqlite", "database/links.db")
	if err != nil {
		log.Fatal("❌ Ошибка подключения к SQLite: ", err)
	}

	// Проверяем соединение
	err = db.Ping()
	if err != nil {
		log.Fatal("❌ Ошибка ping SQLite: ", err)
	}

	// Создаем таблицы
	err = createSQLiteTables()
	if err != nil {
		log.Fatal("❌ Ошибка создания таблиц SQLite: ", err)
	}

	dbType = "sqlite"
	log.Println("✅ Успешно подключено к SQLite")
}

func insertDemoData() {
	// Проверяем, есть ли уже данные
	var count int
	var query string

	if dbType == "postgres" {
		query = "SELECT COUNT(*) FROM links"
	} else {
		query = "SELECT COUNT(*) FROM links"
	}

	err := db.QueryRow(query).Scan(&count)
	if err != nil {
		log.Printf("❌ Ошибка проверки данных: %v", err)
		return
	}

	if count == 0 {
		demoLinks := []Link{
			{
				Title:       "Go Documentation",
				URL:         "https://golang.org/doc/",
				Description: "Официальная документация Go",
				GroupName:   "Programming Languages",
				IsProtected: false,
			},
			{
				Title:       "HTMX Examples",
				URL:         "https://htmx.org/examples/",
				Description: "Примеры использования HTMX",
				GroupName:   "Web Development",
				IsProtected: false,
			},
			{
				Title:       "SQLite Tutorial",
				URL:         "https://www.sqlitetutorial.net/",
				Description: "",
				GroupName:   "Databases",
				IsProtected: false,
			},
			{
				Title:       "Внутренняя документация",
				URL:         "https://internal.company.com/docs",
				Description: "Доступ только для сотрудников",
				GroupName:   "Internal Resources",
				IsProtected: true,
			},
			{
				Title:       "Административная панель",
				URL:         "https://admin.company.com",
				Description: "Только для администраторов",
				GroupName:   "Admin Tools",
				IsProtected: true,
			},
		}

		for _, link := range demoLinks {
			_, err := db.Exec(
				"INSERT INTO links (title, url, description, group_name, is_protected) VALUES ($1, $2, $3, $4, $5)",
				link.Title, link.URL, link.Description, link.GroupName, link.IsProtected,
			)
			if err != nil {
				log.Printf("❌ Ошибка вставки демо-данных: %v", err)
			}
		}
		log.Printf("✅ Добавлено %d демо-ссылок", len(demoLinks))
	} else {
		log.Printf("✅ В базе уже есть %d ссылок", count)
	}
}

// Функция для авторизации через LDAP API
func authenticateUser(username, password string) (*AuthResponse, error) {
	log.Printf("🔄 Попытка авторизации пользователя: %s", username)

	authReq := AuthRequest{
		Username: username,
		Password: password,
	}

	jsonData, err := json.Marshal(authReq)
	if err != nil {
		log.Printf("❌ Ошибка маршалинга запроса для %s: %v", username, err)
		return nil, err
	}

	req, err := http.NewRequest("POST", "https://ldap.itschool25.ru/api/auth", bytes.NewBuffer(jsonData))
	if err != nil {
		log.Printf("❌ Ошибка создания запроса для %s: %v", username, err)
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("❌ Ошибка отправки запроса для %s: %v", username, err)
		return nil, err
	}
	defer resp.Body.Close()

	var authResp AuthResponse
	err = json.NewDecoder(resp.Body).Decode(&authResp)
	if err != nil {
		log.Printf("❌ Ошибка декодирования ответа для %s: %v", username, err)
		return nil, err
	}

	return &authResp, nil
}

// Проверка доступа пользователя с поддержкой пробелов в названиях групп
func checkUserAccess(userGroups []string) (bool, bool, []string, []string) {
	hasAccess := false
	isAdmin := false
	var matchedAccessGroups []string
	var matchedAdminGroups []string

	// Логируем все группы пользователя
	log.Printf("👥 Пользователь состоит в группах: %v", userGroups)

	// Проверяем доступ к сайту (точное совпадение с поддержкой пробелов)
	for _, userGroup := range userGroups {
		for _, allowedGroup := range allowedGroups {
			if userGroup == allowedGroup {
				hasAccess = true
				matchedAccessGroups = append(matchedAccessGroups, userGroup)
				log.Printf("✅ Найдена разрешенная группа для доступа: '%s'", userGroup)
			}
		}
	}

	// Проверяем административные права (точное совпадение с поддержкой пробелов)
	for _, userGroup := range userGroups {
		for _, adminGroup := range adminGroups {
			if userGroup == adminGroup {
				isAdmin = true
				matchedAdminGroups = append(matchedAdminGroups, userGroup)
				log.Printf("🔧 Найдена группа администратора: '%s'", userGroup)
			}
		}
	}

	return hasAccess, isAdmin, matchedAccessGroups, matchedAdminGroups
}

// Middleware для аутентификации
func authRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		session, _ := c.Cookie("user_session")
		if session == "" {
			log.Printf("🔒 Попытка доступа к защищенному ресурсу без сессии")
			c.Redirect(http.StatusSeeOther, "/login")
			c.Abort()
			return
		}

		// Декодируем сессию
		var userSession UserSession
		err := json.Unmarshal([]byte(session), &userSession)
		if err != nil || !userSession.IsAdmin {
			log.Printf("🔒 Невалидная сессия или недостаточно прав для пользователя: %s", userSession.Username)
			c.Redirect(http.StatusSeeOther, "/login")
			c.Abort()
			return
		}

		c.Set("user", userSession)
		c.Next()
	}
}

// Хендлеры
func showLinks(c *gin.Context) {
	// Проверяем авторизацию пользователя
	var currentUser *UserSession
	if session, err := c.Cookie("user_session"); err == nil && session != "" {
		var userSession UserSession
		if json.Unmarshal([]byte(session), &userSession) == nil {
			currentUser = &userSession
		}
	}

	isAuthenticated := currentUser != nil

	// Получаем ссылки в зависимости от авторизации
	var rows *sql.Rows
	var err error

	query := `
		SELECT id, title, url, description, group_name, is_protected, created_at 
		FROM links 
	`

	if !isAuthenticated {
		query += " WHERE is_protected = false"
	}

	query += " ORDER BY group_name, created_at DESC"

	rows, err = db.Query(query)
	if err != nil {
		log.Printf("❌ Ошибка базы данных при получении ссылок: %v", err)
		c.HTML(http.StatusInternalServerError, "error.html", gin.H{"error": "Ошибка базы данных"})
		return
	}
	defer rows.Close()

	var links []Link
	for rows.Next() {
		var link Link
		err := rows.Scan(&link.ID, &link.Title, &link.URL, &link.Description, &link.GroupName, &link.IsProtected, &link.CreatedAt)
		if err != nil {
			log.Printf("❌ Ошибка сканирования строки: %v", err)
			continue
		}
		links = append(links, link)
	}

	// Проверяем ошибки после итерации по строкам
	if err = rows.Err(); err != nil {
		log.Printf("❌ Ошибка при обработке результатов: %v", err)
		c.HTML(http.StatusInternalServerError, "error.html", gin.H{"error": "Ошибка обработки данных"})
		return
	}

	// Группируем ссылки по группам
	groups := make(map[string][]Link)
	for _, link := range links {
		groups[link.GroupName] = append(groups[link.GroupName], link)
	}

	if isAuthenticated {
		log.Printf("👤 Пользователь %s видит все ссылки (включая защищенные)", currentUser.Username)
	} else {
		log.Printf("👤 Гость видит только незащищенные ссылки")
	}

	c.HTML(http.StatusOK, "base.html", gin.H{
		"Title":           "Менеджер ссылок",
		"Groups":          groups,
		"User":            currentUser,
		"IsAuthenticated": isAuthenticated,
	})
}

func showLogin(c *gin.Context) {
	c.HTML(http.StatusOK, "login.html", nil)
}

func login(c *gin.Context) {
	username := c.PostForm("username")
	password := c.PostForm("password")

	if username == "" || password == "" {
		log.Printf("⚠️  Попытка входа с пустыми логином или паролем")
		c.HTML(http.StatusOK, "login.html", gin.H{
			"Error": "Логин и пароль обязательны",
		})
		return
	}

	log.Printf("🔐 Запрос авторизации от пользователя: %s", username)

	// Авторизация через LDAP API
	authResp, err := authenticateUser(username, password)
	if err != nil {
		log.Printf("❌ Ошибка подключения к серверу авторизации для %s: %v", username, err)
		c.HTML(http.StatusOK, "login.html", gin.H{
			"Error": "Ошибка подключения к серверу авторизации",
		})
		return
	}

	if !authResp.Success {
		log.Printf("❌ Неуспешная авторизация для пользователя: %s", username)
		c.HTML(http.StatusOK, "login.html", gin.H{
			"Error": "Логин или пароль не верны",
		})
		return
	}

	log.Printf("✅ Успешная авторизация LDAP для: %s (%s)", authResp.Username, authResp.FullName)

	// Проверяем доступ пользователя
	hasAccess, isAdmin, matchedAccessGroups, matchedAdminGroups := checkUserAccess(authResp.Groups)

	if !hasAccess {
		log.Printf("🚫 Доступ запрещен для %s. Разрешенные группы: %v, Группы пользователя: %v",
			username, allowedGroups, authResp.Groups)
		c.HTML(http.StatusOK, "login.html", gin.H{
			"Error": "Отсутствует доступ в данный раздел, обратитесь к администратору",
		})
		return
	}

	// Логируем результат проверки доступа
	if len(matchedAccessGroups) > 0 {
		log.Printf("🎯 Пользователь %s получил доступ через группы: %v", username, matchedAccessGroups)
	}
	if len(matchedAdminGroups) > 0 {
		log.Printf("👑 Пользователь %s получил права администратора через группы: %v", username, matchedAdminGroups)
	}

	log.Printf("🎉 Успешный вход: %s (%s) - Доступ: %t, Админ: %t",
		authResp.Username, authResp.FullName, hasAccess, isAdmin)

	// Создаем сессию пользователя
	userSession := UserSession{
		Username: authResp.Username,
		FullName: authResp.FullName,
		Groups:   authResp.Groups,
		IsAdmin:  isAdmin,
	}

	sessionJSON, err := json.Marshal(userSession)
	if err != nil {
		log.Printf("❌ Ошибка создания сессии для %s: %v", username, err)
		c.HTML(http.StatusOK, "login.html", gin.H{
			"Error": "Ошибка создания сессии",
		})
		return
	}

	// Устанавливаем куки
	c.SetCookie("user_session", string(sessionJSON), 3600, "/", "", false, true)

	if isAdmin {
		log.Printf("➡️  Перенаправление администратора %s в панель управления", username)
		c.Redirect(http.StatusSeeOther, "/admin")
	} else {
		log.Printf("➡️  Перенаправление пользователя %s на главную страницу", username)
		c.Redirect(http.StatusSeeOther, "/")
	}
}

func logout(c *gin.Context) {
	// Получаем информацию о пользователе перед выходом
	var userInfo string
	if session, err := c.Cookie("user_session"); err == nil && session != "" {
		var userSession UserSession
		if json.Unmarshal([]byte(session), &userSession) == nil {
			userInfo = userSession.Username
		}
	}

	c.SetCookie("user_session", "", -1, "/", "", false, true)

	if userInfo != "" {
		log.Printf("🚪 Выход пользователя: %s", userInfo)
	} else {
		log.Printf("🚪 Выход пользователя: неизвестный")
	}

	c.Redirect(http.StatusSeeOther, "/")
}

func adminDashboard(c *gin.Context) {
	userSession, _ := c.Get("user")

	c.HTML(http.StatusOK, "dashboard.html", gin.H{
		"Title": "Панель управления",
		"User":  userSession,
	})
}

func getLinks(c *gin.Context) {
	rows, err := db.Query(`
		SELECT id, title, url, description, group_name, is_protected, created_at 
		FROM links 
		ORDER BY created_at DESC
	`)
	if err != nil {
		log.Printf("❌ Ошибка базы данных: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer rows.Close()

	var links []Link
	for rows.Next() {
		var link Link
		err := rows.Scan(&link.ID, &link.Title, &link.URL, &link.Description, &link.GroupName, &link.IsProtected, &link.CreatedAt)
		if err != nil {
			log.Printf("❌ Ошибка сканирования: %v", err)
			continue
		}
		links = append(links, link)
	}

	c.HTML(http.StatusOK, "links.html", gin.H{"Links": links})
}

func createLink(c *gin.Context) {
	userSession, _ := c.Get("user")

	title := c.PostForm("title")
	url := c.PostForm("url")
	description := c.PostForm("description")
	groupName := c.PostForm("group_name")
	isProtected := c.PostForm("is_protected") == "on"

	if title == "" || url == "" || groupName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Title, URL и группа обязательны"})
		return
	}

	_, err := db.Exec(
		"INSERT INTO links (title, url, description, group_name, is_protected) VALUES ($1, $2, $3, $4, $5)",
		title, url, description, groupName, isProtected,
	)
	if err != nil {
		log.Printf("❌ Ошибка добавления ссылки: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protectedStatus := "публичную"
	if isProtected {
		protectedStatus = "защищенную"
	}
	log.Printf("➕ Администратор %s добавил %s ссылку: '%s' в группу '%s'",
		userSession.(UserSession).Username, protectedStatus, title, groupName)

	c.Header("HX-Trigger", "linkUpdated")
	c.String(http.StatusOK, "")
}

// Показать форму редактирования ссылки
func showEditLinkForm(c *gin.Context) {
	id := c.Param("id")

	var link Link
	err := db.QueryRow(`
		SELECT id, title, url, description, group_name, is_protected, created_at 
		FROM links WHERE id = $1
	`, id).Scan(&link.ID, &link.Title, &link.URL, &link.Description, &link.GroupName, &link.IsProtected, &link.CreatedAt)

	if err != nil {
		log.Printf("❌ Ошибка получения ссылки для редактирования: %v", err)
		c.JSON(http.StatusNotFound, gin.H{"error": "Ссылка не найдена"})
		return
	}

	c.HTML(http.StatusOK, "edit_link.html", gin.H{
		"Link": link,
	})
}

// Обновить ссылку (обработчик PUT запроса)
func updateLinkHandler(c *gin.Context) {
	userSession, _ := c.Get("user")

	id := c.Param("id")
	title := c.PostForm("title")
	url := c.PostForm("url")
	description := c.PostForm("description")
	groupName := c.PostForm("group_name")
	isProtected := c.PostForm("is_protected") == "on"

	if title == "" || url == "" || groupName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Title, URL и группа обязательны"})
		return
	}

	_, err := db.Exec(
		"UPDATE links SET title = $1, url = $2, description = $3, group_name = $4, is_protected = $5 WHERE id = $6",
		title, url, description, groupName, isProtected, id,
	)
	if err != nil {
		log.Printf("❌ Ошибка обновления ссылки: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protectedStatus := "публичную"
	if isProtected {
		protectedStatus = "защищенную"
	}
	log.Printf("✏️  Администратор %s обновил %s ссылку ID: %s, группа: '%s'",
		userSession.(UserSession).Username, protectedStatus, id, groupName)

	c.Header("HX-Trigger", "linkUpdated")
	c.String(http.StatusOK, "Ссылка обновлена")
}

func deleteLink(c *gin.Context) {
	userSession, _ := c.Get("user")

	id := c.Param("id")

	_, err := db.Exec("DELETE FROM links WHERE id = $1", id)
	if err != nil {
		log.Printf("❌ Ошибка удаления ссылки: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	log.Printf("🗑️  Администратор %s удалил ссылку ID: %s", userSession.(UserSession).Username, id)

	c.Header("HX-Trigger", "linkUpdated")
	c.String(http.StatusOK, "")
}

func getGroups(c *gin.Context) {
	rows, err := db.Query("SELECT DISTINCT group_name FROM links ORDER BY group_name")
	if err != nil {
		log.Printf("❌ Ошибка получения групп: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer rows.Close()

	var groups []string
	for rows.Next() {
		var group string
		rows.Scan(&group)
		groups = append(groups, group)
	}

	c.JSON(http.StatusOK, groups)
}
