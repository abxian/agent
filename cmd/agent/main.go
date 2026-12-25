package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/nezhahq/service"
	"github.com/urfave/cli/v2"

	"github.com/shenxianhq/agent/cmd/agent/commands"
	"github.com/shenxianhq/agent/model"
	"github.com/shenxianhq/agent/pkg/logger"
)

var (
	version           = "shenxian-proxy-shell-dev"
	arch              = runtime.GOARCH
	executablePath    string
	defaultConfigPath = loadDefaultConfigPath()
	agentConfig       model.AgentConfig
)

var (
	println = logger.Println
	printf  = logger.Printf
)

func loadDefaultConfigPath() string {
	var err error
	executablePath, err = os.Executable()
	if err != nil {
		return ""
	}
	configName := "config.yml"
	switch standaloneMode {
	case "user":
		configName = "config-user.yml"
	case "admin":
		configName = "config-admin.yml"
	}
	return filepath.Join(filepath.Dir(executablePath), configName)
}

func preRun(configPath string) error {
	if configPath == "" {
		configPath = defaultConfigPath
	}

	var configErr error
	if standaloneMode != "" {
		configErr = readStandaloneConfig()
	} else {
		configErr = agentConfig.Read(configPath)
	}
	if configErr != nil {
		return fmt.Errorf("init config failed: %v", configErr)
	}
	return nil
}

func buildServiceConfig(exePath, defaultCfgPath, cfgPath string) *service.Config {
	name := filepath.Base(exePath)
	if cfgPath != defaultCfgPath && cfgPath != "" {
		sum := md5.Sum([]byte(cfgPath))
		name = fmt.Sprintf("%s-%s", name, hex.EncodeToString(sum[:])[:7])
	}
	args := []string{"-c", cfgPath}
	return &service.Config{
		Name:             name,
		DisplayName:      filepath.Base(exePath),
		Arguments:        args,
		Description:      "神仙监控 Agent",
		WorkingDirectory: filepath.Dir(exePath),
		Option: map[string]interface{}{
			"OnFailure": "restart",
		},
	}
}

func resolveServiceConfigPath(c *cli.Context) string {
	path := c.String("config")
	if path == "" && c.Lineage() != nil {
		for _, parent := range c.Lineage() {
			if p := parent.String("config"); p != "" {
				path = p
				break
			}
		}
	}
	if path == "" {
		args := c.Args().Slice()
		for i := 1; i < len(args); i++ {
			if (args[i] == "-c" || args[i] == "--config" || args[i] == "-config") && i+1 < len(args) {
				path = args[i+1]
				break
			}
		}
	}
	if path == "" {
		path = defaultConfigPath
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func main() {
	relaunched, err := relaunchStandaloneAdminIfNeeded()
	if err != nil {
		log.Fatalf("request administrator privileges: %v", err)
	}
	if relaunched {
		return
	}
	prepared, err := prepareStandaloneExecutable()
	if err != nil {
		log.Fatalf("prepare standalone executable: %v", err)
	}
	if prepared {
		return
	}

	app := &cli.App{
		Usage:   "神仙监控 Agent (Proxy + Shell)",
		Version: version,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "config", Aliases: []string{"c"}, Usage: "配置文件路径"},
			&cli.BoolFlag{Name: "check-config", Usage: "校验配置文件并退出"},
		},
		Action: func(c *cli.Context) error {
			path := c.String("config")
			if err := preRun(path); err != nil {
				return err
			}
			if c.Bool("check-config") {
				return nil
			}
			runService("", "")
			return nil
		},
		Commands: []*cli.Command{
			{
				Name:      "service",
				Usage:     "服务操作",
				UsageText: "<install/uninstall/start/stop/restart>",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "config", Aliases: []string{"c"}, Usage: "配置文件路径"},
				},
				Action: func(c *cli.Context) error {
					arg := c.Args().Get(0)
					if arg == "" {
						return cli.Exit("必须指定一个参数", 1)
					}
					runService(arg, resolveServiceConfigPath(c))
					return nil
				},
			},
		},
	}

	if err := app.Run(os.Args); err != nil {
		log.Fatal(err)
	}
}

func runService(action string, path string) {
	svcConfig := buildServiceConfig(executablePath, defaultConfigPath, path)

	prg := &commands.Program{
		Exit: make(chan struct{}),
		Run: func(ctx context.Context) {
			if err := runAgent(ctx, agentConfig); err != nil {
				_ = logger.Error(err)
			}
		},
	}
	s, err := service.New(prg, svcConfig)
	if err != nil {
		printf("创建服务时出错，以普通模式运行: %v", err)
		if runErr := runAgent(context.Background(), agentConfig); runErr != nil {
			log.Fatal(runErr)
		}
		return
	}
	prg.Service = s

	serviceLogger, err := logger.NewShenxianServiceLogger(s, nil)
	if err != nil {
		printf("获取 service logger 时出错: %+v", err)
		logger.InitDefaultLogger(agentConfig.Debug, service.ConsoleLogger)
	} else {
		logger.InitDefaultLogger(agentConfig.Debug, serviceLogger)
	}

	if action == "install" {
		initName := s.Platform()
		if err := agentConfig.ReadForInstall(path); err != nil {
			log.Fatalf("init config failed: %v", err)
		}
		printf("Init system is: %s", initName)
	}

	if len(action) != 0 {
		err := service.Control(s, action)
		if err != nil {
			log.Fatal(err)
		}
		return
	}

	if err := s.Run(); err != nil {
		_ = logger.Error(err)
	}
}
