package recipe

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type stackSpec struct {
	ServerImage   string
	DatabaseImage string
	RedisImage    string
	DBUser        string
	DBPassword    string
	DBName        string
}

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Image         string `yaml:"image"`
	ContainerName string `yaml:"container_name"`
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-([^}]*))?\}`)

func loadStackSpec(composePath, envPath, dbUser, dbName string) (stackSpec, error) {
	spec := stackSpec{
		DatabaseImage: "postgres:16-alpine",
		RedisImage:    "docker.io/valkey/valkey:9",
		DBUser:        firstNonEmpty(dbUser, "postgres"),
		DBName:        firstNonEmpty(dbName, "immich"),
		DBPassword:    "keepwell-drill",
	}
	env := map[string]string{}
	if envPath != "" {
		parsed, err := parseEnvFile(envPath)
		if err != nil {
			return stackSpec{}, err
		}
		env = parsed
		spec.DBUser = firstNonEmpty(env["DB_USERNAME"], spec.DBUser)
		spec.DBName = firstNonEmpty(env["DB_DATABASE_NAME"], spec.DBName)
		if env["DB_PASSWORD"] != "" {
			spec.DBPassword = env["DB_PASSWORD"]
		}
	}
	if composePath == "" {
		return spec, nil
	}
	raw, err := os.ReadFile(composePath)
	if err != nil {
		return stackSpec{}, fmt.Errorf("immich compose file: %w", err)
	}
	var file composeFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return stackSpec{}, fmt.Errorf("parse immich compose: %w", err)
	}
	spec.ServerImage = interpolate(serviceImage(file, "immich-server", "immich-server"), env)
	if image := interpolate(serviceImage(file, "database", "immich_postgres"), env); image != "" {
		spec.DatabaseImage = image
	}
	if image := interpolate(serviceImage(file, "redis", "immich_redis"), env); image != "" {
		spec.RedisImage = image
	}
	return spec, nil
}

func serviceImage(file composeFile, service, container string) string {
	if svc, ok := file.Services[service]; ok && svc.Image != "" {
		return svc.Image
	}
	for name, svc := range file.Services {
		if svc.ContainerName == container || strings.Contains(svc.Image, service) {
			return svc.Image
		}
		if name == container {
			return svc.Image
		}
	}
	return ""
}

func parseEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("immich env file: %w", err)
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return out, sc.Err()
}

func interpolate(image string, env map[string]string) string {
	if image == "" {
		return ""
	}
	return envRef.ReplaceAllStringFunc(image, func(match string) string {
		parts := envRef.FindStringSubmatch(match)
		if value := env[parts[1]]; value != "" {
			return value
		}
		if os.Getenv(parts[1]) != "" {
			return os.Getenv(parts[1])
		}
		return parts[3]
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
