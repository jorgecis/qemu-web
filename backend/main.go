package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"sync"

	"github.com/google/uuid"

	"github.com/creack/pty"
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/logger"
)

// QemuSession represents a running QEMU instance
type QemuSession struct {
	ID        string
	Cmd       *exec.Cmd
	Pty       *os.File
	WebSocket *websocket.Conn
}

type StartRequest struct {
	ImagePath string `json:"imagePath"`
	UseNet    bool   `json:"useNet"`
	MMCPath   string `json:"mmcPath"`
}

var (
	sessions = make(map[string]*QemuSession)
	mu       sync.Mutex
)

func main() {
	app := fiber.New()

	app.Use(logger.New())
	app.Use(cors.New())

	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString("QEMU Web Backend is Running")
	})

	// Upgrade middleware for WebSocket
	app.Use("/ws", func(c *fiber.Ctx) error {
		if websocket.IsWebSocketUpgrade(c) {
			c.Locals("allowed", true)
			return c.Next()
		}
		return fiber.ErrUpgradeRequired
	})

	api := app.Group("/api")
	api.Get("/sessions", getSessions)
	api.Post("/upload", uploadFile)
	api.Post("/start", startSession)
	api.Post("/stop", stopSession)

	app.Get("/ws/:id", websocket.New(handleWebSocket))

	log.Fatal(app.Listen(":8080"))
}

func getSessions(c *fiber.Ctx) error {
	mu.Lock()
	defer mu.Unlock()
	list := make([]string, 0, len(sessions))
	for id := range sessions {
		list = append(list, id)
	}
	return c.JSON(fiber.Map{"sessions": list})
}

func uploadFile(c *fiber.Ctx) error {
	file, err := c.FormFile("file")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "No file uploaded"})
	}

	// Ensure upload directory exists
	if _, err := os.Stat("../uploads"); os.IsNotExist(err) {
		os.Mkdir("../uploads", 0755)
	}

	// Save file with original name or uuid
	// filename := fmt.Sprintf("%s-%s", uuid.New().String(), file.Filename)
	filename := file.Filename // Keep original name for now, or use UUID
	path := fmt.Sprintf("../uploads/%s", filename)

	if err := c.SaveFile(file, path); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	return c.JSON(fiber.Map{"status": "success", "path": path})
}

func startSession(c *fiber.Ctx) error {
	mu.Lock()
	defer mu.Unlock()

	if len(sessions) >= 4 {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "Max sessions reached"})
	}

	var req StartRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request"})
	}

	id := uuid.New().String()

	// Construct QEMU command
	// Using basic arguments for OpenBMC (AST2500/Romulus)
	args := []string{
		"-M", "romulus-bmc",
		"-m", "512",
		"-nographic",
		"-drive", fmt.Sprintf("file=%s,format=raw,if=mtd", req.ImagePath),
	}

	if req.UseNet {
		// User networking with port forwarding
		// Forward host port (random or fixed?) -> guest 22/80/443?
		// For simplicity, just enable user net for outbound access.
		// If ingress is needed, we need to manage ports.
		args = append(args, "-net", "nic", "-net", "user")
	}

	if req.MMCPath != "" {
		args = append(args, "-drive", fmt.Sprintf("file=%s,format=raw,if=sd", req.MMCPath))
	}

	cmd := exec.Command("qemu-system-arm", args...)

	// Create PTY
	ptmx, err := pty.Start(cmd)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to start QEMU"})
	}

	session := &QemuSession{
		ID:  id,
		Cmd: cmd,
		Pty: ptmx,
	}
	sessions[id] = session

	// Goroutine to wait for process exit
	go func() {
		cmd.Wait()
		mu.Lock()
		delete(sessions, id)
		mu.Unlock()
		ptmx.Close()
	}()

	return c.JSON(fiber.Map{"sessionId": id})
}

func stopSession(c *fiber.Ctx) error {
	type StopRequest struct {
		ID string `json:"id"`
	}
	var req StopRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request"})
	}

	mu.Lock()
	session, ok := sessions[req.ID]
	mu.Unlock()

	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Session not found"})
	}

	if session.Cmd != nil && session.Cmd.Process != nil {
		session.Cmd.Process.Kill()
	}

	return c.JSON(fiber.Map{"status": "stopped"})
}

func handleWebSocket(c *websocket.Conn) {
	id := c.Params("id")
	mu.Lock()
	session, ok := sessions[id]
	mu.Unlock()

	if !ok {
		log.Println("Session not found:", id)
		c.Close()
		return
	}

	// Update session with websocket connection
	// We might not need to store it if we just copy here
	// session.WebSocket = c

	// Bi-directional copy
	// WebSocket -> PTY
	go func() {
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			session.Pty.Write(msg)
		}
	}()

	// PTY -> WebSocket
	buf := make([]byte, 1024)
	for {
		n, err := session.Pty.Read(buf)
		if err != nil {
			break // Process exited or error
		}
		if err := c.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
			break
		}
	}
	c.Close()
}
