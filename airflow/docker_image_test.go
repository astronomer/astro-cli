package airflow

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/docker/cli/cli/config/types"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/jsonmessage"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/mock"

	"github.com/astronomer/astro-cli/airflow/mocks"
	airflowTypes "github.com/astronomer/astro-cli/airflow/types"
	"github.com/astronomer/astro-cli/pkg/fileutil"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

var errMock = errors.New("build error")

func countOccurrences(haystack []string, needle string) (count int) {
	for _, s := range haystack {
		if s == needle {
			count++
		}
	}
	return count
}

func (s *Suite) TestDockerImageBuild() {
	handler := DockerImage{
		imageName: "testing",
	}

	cwd, err := os.Getwd()
	s.NoError(err)

	dockerIgnoreFile := cwd + "/.dockerignore"
	fileutil.WriteStringToFile(dockerIgnoreFile, "")
	defer afero.NewOsFs().Remove(dockerIgnoreFile)

	options := airflowTypes.ImageBuildConfig{
		Path:            cwd,
		TargetPlatforms: []string{"linux/amd64"},
		NoCache:         false,
	}

	s.Run("build success", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		err = handler.Build("", []string{"secret"}, options)
		s.NoError(err)
	})

	s.Run("build --no-cache", func() {
		options.NoCache = true
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "--no-cache")
			return nil
		}
		err = handler.Build("", nil, options)
		s.NoError(err)
	})

	s.Run("build with no --pull", func() {
		dockerfileContent := "FROM nginx"
		dockerfile, _ := os.CreateTemp(os.TempDir(), "temp-Dockerfile")
		defer os.Remove(dockerfile.Name())
		dockerfile.WriteString(dockerfileContent)
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.NotContains(args, "--pull")
			return nil
		}
		err = handler.Build(dockerfile.Name(), nil, options)
		s.NoError(err)
	})

	s.Run("build with no --pull with multiple images", func() {
		dockerfileContent := `FROM nginx
FROM quay.io/astronomer/astro-runtime:12.0.0`
		dockerfile, _ := os.CreateTemp(os.TempDir(), "temp-Dockerfile")
		defer os.Remove(dockerfile.Name())
		dockerfile.WriteString(dockerfileContent)
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.NotContains(args, "--pull")
			return nil
		}
		err = handler.Build(dockerfile.Name(), nil, options)
		s.NoError(err)
	})

	s.Run("build with --pull", func() {
		dockerfileContent := "FROM quay.io/astronomer/astro-runtime:12.0.0"
		dockerfile, _ := os.CreateTemp(os.TempDir(), "temp-Dockerfile")
		defer os.Remove(dockerfile.Name())
		dockerfile.WriteString(dockerfileContent)
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "--pull")
			return nil
		}
		err = handler.Build(dockerfile.Name(), nil, options)
		s.NoError(err)
	})

	s.Run("build with a single build secret", func() {
		dockerfile, _ := os.CreateTemp(os.TempDir(), "temp-Dockerfile")
		defer os.Remove(dockerfile.Name())
		dockerfile.WriteString("FROM nginx")
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Equal(1, countOccurrences(args, "--secret"))
			s.Contains(args, "id=mysecret,src=secrets.txt")
			return nil
		}
		err = handler.Build(dockerfile.Name(), []string{"id=mysecret,src=secrets.txt"}, options)
		s.NoError(err)
	})

	s.Run("build with multiple build secrets", func() {
		dockerfile, _ := os.CreateTemp(os.TempDir(), "temp-Dockerfile")
		defer os.Remove(dockerfile.Name())
		dockerfile.WriteString("FROM nginx")
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Equal(2, countOccurrences(args, "--secret"))
			s.Contains(args, "id=aws,src=credentials")
			s.Contains(args, "id=PLATFORM_PASSWORD,env=PLATFORM_PASSWORD")
			return nil
		}
		err = handler.Build(dockerfile.Name(), []string{"id=aws,src=credentials", "id=PLATFORM_PASSWORD,env=PLATFORM_PASSWORD"}, options)
		s.NoError(err)
	})

	s.Run("build --label", func() {
		options.Labels = []string{"io.astronomer.skip.revision=true"}
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "--label", "io.astronomer.skip.revision=true")
			return nil
		}
		err = handler.Build("", nil, options)
		s.NoError(err)
	})
	s.Run("build error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return errMock
		}
		err = handler.Build("", nil, options)
		s.Errorf(err, "expected build error")
	})
	s.Run("unable to read file error", func() {
		options := airflowTypes.ImageBuildConfig{
			Path:            "incorrect-path",
			TargetPlatforms: []string{"linux/amd64"},
			NoCache:         false,
		}

		err = handler.Build("", nil, options)
		s.Error(err)
	})
}

func (s *Suite) TestDockerImagePytest() {
	handler := DockerImage{
		imageName: "testing",
	}

	cwd, err := os.Getwd()
	s.NoError(err)

	dockerIgnoreFile := cwd + "/.dockerignore"
	fileutil.WriteStringToFile(dockerIgnoreFile, "")
	defer afero.NewOsFs().Remove(dockerIgnoreFile)

	options := airflowTypes.ImageBuildConfig{
		Path:            cwd,
		TargetPlatforms: []string{"linux/amd64"},
		NoCache:         false,
	}

	s.Run("pytest success", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		_, err = handler.Pytest("", "", "", "", []string{}, true, options)
		s.NoError(err)
	})

	s.Run("create error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			switch {
			case args[0] == "create":
				return errMock
			default:
				return nil
			}
		}
		_, err = handler.Pytest("", "", "", "", []string{}, true, options)
		s.Error(err)
	})

	s.Run("start error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			switch {
			case args[0] == "start":
				return errMock
			case args[0] == "inspect":
				stdout.Write([]byte(`exit code 1`)) // making sure exit code is captured properly
				return nil
			default:
				return nil
			}
		}
		out, err := handler.Pytest("", "", "", "", []string{}, true, options)
		s.Error(err)
		s.Equal(out, "exit code 1")
	})

	s.Run("exit code trimmed to clean integer", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			switch {
			case args[0] == "start":
				return errMock
			case args[0] == "inspect":
				stdout.Write([]byte("10\n")) // docker inspect prints the code with a trailing newline
				return nil
			default:
				return nil
			}
		}
		out, err := handler.Pytest("", "", "", "", []string{}, true, options)
		s.Error(err)
		s.Equal("10", out)
	})

	s.Run("copy error", func() {
		// Create a directory so the docker cp loop has something to copy
		dagsDir := cwd + "/dags"
		s.NoError(os.MkdirAll(dagsDir, os.ModePerm))
		defer os.RemoveAll(dagsDir)

		var last string
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			last = strings.Join(args, " ")
			switch {
			case args[0] == "cp":
				return errMock
			default:
				return nil
			}
		}
		_, err = handler.Pytest("", cwd, "", "", []string{}, true, options)
		s.Error(err)
		s.Equal("rm astro-pytest", last, "a failed copy-in removes the container")
	})

	// Project dirs go in with docker cp, never a bind mount: a bind-mount path
	// is resolved on the daemon's machine, so a remote daemon (Jenkins,
	// CircleCI setup_remote_docker) would mount empty dirs. include/ is
	// copied back out before the container is removed, so test artifacts
	// written there reach the host.
	s.Run("project dirs copied in and include copied back out", func() {
		home := s.T().TempDir()
		for _, dir := range []string{"dags", "tests", "include", ".astro"} {
			s.NoError(os.Mkdir(home+"/"+dir, os.ModePerm))
		}

		var calls []string
		var createArgs []string
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			if args[0] == "create" {
				createArgs = args
			}
			calls = append(calls, strings.Join(args, " "))
			return nil
		}
		_, err = handler.Pytest("", home, "", "", []string{}, false, options)
		s.NoError(err)

		s.NotContains(createArgs, "-v")
		for _, arg := range createArgs {
			s.NotContains(arg, ":/usr/local/airflow/")
		}

		index := func(call string) int {
			for i, c := range calls {
				if c == call {
					return i
				}
			}
			s.Require().Failf("missing call", "%q not in %q", call, calls)
			return -1
		}
		start := index("start astro-pytest -a")
		for _, dir := range []string{"dags", "tests", "include", ".astro"} {
			s.Less(index("cp -a "+home+"/"+dir+" astro-pytest:/usr/local/airflow/"), start, dir+" copied in before start")
		}
		s.NotContains(calls, "cp -a "+home+"/plugins astro-pytest:/usr/local/airflow/", "a missing dir is not copied")

		copyOut := index("cp astro-pytest:/usr/local/airflow/include/. " + home + "/include")
		s.Greater(copyOut, start)
		s.Less(copyOut, len(calls)-1)
		s.Equal("rm astro-pytest", calls[len(calls)-1], "include copied out before the container is removed")
	})

	s.Run("pytest error", func() {
		options = airflowTypes.ImageBuildConfig{
			Path:            cwd,
			TargetPlatforms: []string{"linux/amd64"},
			NoCache:         false,
		}

		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return errMock
		}
		_, err = handler.Pytest("", "", "", "", []string{}, false, options)
		s.Contains(err.Error(), errMock.Error())
	})
	s.Run("unable to read file error", func() {
		options := airflowTypes.ImageBuildConfig{
			Path:            "incorrect-path",
			TargetPlatforms: []string{"linux/amd64"},
			NoCache:         false,
		}

		_, err = handler.Pytest("", "", "", "", []string{}, false, options)
		s.Error(err)
	})
}

func (s *Suite) TestDockerCreatePipFreeze() {
	handler := DockerImage{
		imageName: "testing",
	}

	cwd, err := os.Getwd()
	s.NoError(err)

	pipFreeze := cwd + "/pip-freeze-test.txt"
	defer afero.NewOsFs().Remove(pipFreeze)

	s.Run("create pip freeze success", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		err := handler.CreatePipFreeze("", pipFreeze)
		s.NoError(err)
	})
	s.Run("create pip freeze error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return errMock
		}
		err := handler.CreatePipFreeze("", pipFreeze)
		s.Error(err)
	})
	s.Run("unable to read file error", func() {
		err := handler.CreatePipFreeze("", "")
		s.Error(err)
	})
}

func (s *Suite) TestDockerPull() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("pull image without username", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		err := handler.Pull("", "", "")
		s.NoError(err)
	})

	s.Run("pull image with username", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		err := handler.Pull("", "username", "")
		s.NoError(err)
	})

	s.Run("pull login uses stdin, not a shell, for the password", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		const trickyPass = `p$(whoami)"'` + "`id`"
		var gotCmd string
		var gotStdin string
		var gotArgs []string
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			gotCmd = cmd
			gotStdin = stdin
			gotArgs = args
			return nil
		}
		err := handler.Pull("", "username", trickyPass)
		s.NoError(err)
		s.Equal(trickyPass, gotStdin, "password must reach the login command unmodified, not interpolated into a shell string")
		s.assertStdinLogin(gotCmd, gotArgs, "username", nil, trickyPass)
	})
	s.Run("pull error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return errMock
		}
		err := handler.Pull("", "", "")
		s.Error(err)
	})

	s.Run("login error", func() {
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			return errMock
		}
		err := handler.Pull("", "username", "")
		s.Error(err)
	})

	for _, tc := range []struct {
		input         string
		username      string
		platform      string
		expected      string
		expectedLogin string
	}{
		{"images.astronomer.io/foo/bar:123", "username", testUtil.CloudPlatform, "images.astronomer.io/foo/bar:123", "images.astronomer.io"},
		{"images.astronomer.io/foo/bar:123", "username", testUtil.LocalPlatform, "images.astronomer.io/foo/bar:123", "localhost"},
		// Software doesn't pass a username to Push
		{"images.software/foo/bar:123", "", testUtil.SoftwarePlatform, "images.software/foo/bar:123", ""},
	} {
		s.Run(tc.input, func() {
			testUtil.InitTestConfig(tc.platform)
			pullSeen := false
			loginSeen := false
			cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
				if cmd == "docker" && args[0] == "pull" {
					s.Contains(args, tc.expected)
					pullSeen = true
					return nil
				}
				return fmt.Errorf("unexpected command %q %q", cmd, args)
			}
			cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
				// Login must go straight to the container runtime, never through a shell.
				s.Equal("docker", cmd)
				s.Contains(args[len(args)-1], tc.expectedLogin)
				loginSeen = true
				return nil
			}
			err := handler.Pull(tc.input, tc.username, "")
			s.NoError(err)
			s.True(pullSeen)
			s.Equal(loginSeen, tc.expectedLogin != "", "docker login expected to be seen %v", tc.expectedLogin != "")
		})
	}
}

func (s *Suite) TestDockerImagePush() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("docker tag failure", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "tag")
			return errMockDocker
		}

		_, err := handler.Push("test", "", "test", false)
		s.ErrorIs(err, errMockDocker)
	})

	// Set the default for the rest of the subtests -- run without error
	cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error { return nil }
	cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error { return nil }

	s.Run("success", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error { return nil }

		displayJSONMessagesToStream = func(_ io.ReadCloser, _ func(jsonmessage.JSONMessage)) error {
			return nil
		}

		_, err := handler.Push("test", "test-username", "test", false)
		s.NoError(err)
	})

	s.Run("success with docker cred store", func() {
		displayJSONMessagesToStream = func(_ io.ReadCloser, _ func(jsonmessage.JSONMessage)) error {
			return nil
		}

		_, err := handler.Push("test", "", "", false)
		s.NoError(err)
	})

	for _, tc := range []struct {
		input         string
		username      string
		platform      string
		expected      string
		expectedLogin string
	}{
		{"images.astronomer.io/foo/bar:123", "username", testUtil.CloudPlatform, "images.astronomer.io/foo/bar:123", "images.astronomer.io"},
		{"images.dataplane/foo/bar:123", "username", testUtil.CloudPlatform, "images.dataplane/foo/bar:123", "images.dataplane"},
		{"images.astronomer.io/foo/bar:123", "username", testUtil.LocalPlatform, "images.astronomer.io/foo/bar:123", "localhost:5555"},
		// Software doesn't pass a username to Push
		{"images.software/foo/bar:123", "", testUtil.SoftwarePlatform, "images.software/foo/bar:123", ""},
	} {
		s.Run(tc.input, func() {
			testUtil.InitTestConfig(tc.platform)

			mockClient := new(mocks.DockerCLIClient)
			mockClient.On("NegotiateAPIVersion", context.Background()).Once()
			mockClient.On("ImagePush", context.Background(), tc.expected, mock.MatchedBy(func(opts image.PushOptions) bool {
				decodedAuth, err := base64.URLEncoding.DecodeString(opts.RegistryAuth)
				if err != nil {
					return false
				}

				authConfig := map[string]string{}
				err = json.Unmarshal(decodedAuth, &authConfig)
				if err != nil {
					return false
				}

				expected := map[string]string{}
				if tc.expectedLogin != "" {
					expected = map[string]string{
						"username":      "username",
						"serveraddress": tc.expectedLogin,
					}
				}

				return s.Equal(expected, authConfig)
			})).Return(io.NopCloser(strings.NewReader("{}")), nil).Once()

			getDockerClient = func() (client.APIClient, error) { return mockClient, nil }

			_, err := handler.Push(tc.input, tc.username, "", false)
			s.NoError(err)
			mockClient.AssertExpectations(s.T())
		})
	}

	s.Run("docker library failure", func() {
		// This path is used to support running Colima whichn is "docker-cli compatible" but wasn't 100% library compatible in the past.
		// That was 3 years ago though, so we should re-test and work out if this fallback to using bash is still needed or not
		getDockerClient = func() (client.APIClient, error) { return nil, fmt.Errorf("foreced error") }
		_, err := handler.Push("repo/test/image", "username", "", false)
		s.NoError(err)
	})
}

func (s *Suite) TestDockerImagePushWithGetRepoImageSha() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("When sha is expected to be returned from Push", func() {
		expectedImage := "images.software/foo/bar:123"
		username := ""
		remoteImage := "images.software/foo/bar:123"
		expectedSha := "sha256:test_sha"

		testUtil.InitTestConfig(testUtil.SoftwarePlatform)

		mockClient := new(mocks.DockerCLIClient)
		mockClient.On("NegotiateAPIVersion", context.Background()).Once()
		mockClient.On("ImagePush", context.Background(), expectedImage, mock.MatchedBy(func(opts image.PushOptions) bool {
			decodedAuth, err := base64.URLEncoding.DecodeString(opts.RegistryAuth)
			if err != nil {
				return false
			}

			authConfig := map[string]string{}
			err = json.Unmarshal(decodedAuth, &authConfig)
			if err != nil {
				return false
			}

			expected := map[string]string{}

			return s.Equal(expected, authConfig)
		})).Return(io.NopCloser(strings.NewReader("{}")), nil).Once()

		getDockerClient = func() (client.APIClient, error) { return mockClient, nil }

		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			if stdout != nil {
				io.WriteString(stdout, `["images.software/image@sha256:test_sha"]`)
			}
			return nil
		}

		sha, err := handler.Push(remoteImage, username, "", true)
		s.Equal(expectedSha, sha)
		s.NoError(err)
		mockClient.AssertExpectations(s.T())
	})

	s.Run("When sha is expected to be returned from Push but GetImageRepoSHA throws an error", func() {
		expectedImage := "images.software/foo/bar:123"
		username := ""
		remoteImage := "images.software/foo/bar:123"
		expectedError := fmt.Errorf("failed to get digests for image %s: %w", handler.imageName, errors.New("test_error"))

		testUtil.InitTestConfig(testUtil.SoftwarePlatform)

		mockClient := new(mocks.DockerCLIClient)
		mockClient.On("NegotiateAPIVersion", context.Background()).Once()
		mockClient.On("ImagePush", context.Background(), expectedImage, mock.MatchedBy(func(opts image.PushOptions) bool {
			decodedAuth, err := base64.URLEncoding.DecodeString(opts.RegistryAuth)
			if err != nil {
				return false
			}

			authConfig := map[string]string{}
			err = json.Unmarshal(decodedAuth, &authConfig)
			if err != nil {
				return false
			}

			expected := map[string]string{}

			return s.Equal(expected, authConfig)
		})).Return(io.NopCloser(strings.NewReader("{}")), nil).Once()

		getDockerClient = func() (client.APIClient, error) { return mockClient, nil }

		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			// if args[0] contain inspect, return error
			if strings.Contains(args[0], "inspect") {
				return errors.New("test_error")
			}
			return nil
		}

		sha, err := handler.Push(remoteImage, username, "", true)
		s.Equal("", sha)
		s.Equal(expectedError, err)
		mockClient.AssertExpectations(s.T())
	})
}

func (s *Suite) TestDockerImageGetLabel() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("success", func() {
		mockLabel := "test-label"
		mockResp := "test-response"
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args[2], mockLabel)
			io.WriteString(stdout, mockResp)
			return nil
		}

		resp, err := handler.GetLabel("", mockLabel)
		s.NoError(err)
		s.Equal(mockResp, resp)
	})

	s.Run("cmdExec error", func() {
		mockLabel := "test-label"
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args[2], mockLabel)
			return errMockDocker
		}

		_, err := handler.GetLabel("", mockLabel)
		s.ErrorIs(err, errMockDocker)
	})

	s.Run("cmdExec failure", func() {
		mockLabel := "test-label"
		mockErrResp := "test-err-response"
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args[2], mockLabel)
			io.WriteString(stderr, mockErrResp)
			return nil
		}

		_, err := handler.GetLabel("", mockLabel)
		s.ErrorIs(err, errGetImageLabel)
	})
}

func (s *Suite) TestDockerImageHasEnvVarWithPrefix() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("prefix present", func() {
		mockResp := `["ASTRO_AGENT_CLIENT_PROCESS_SPAWNER__PYTHON_EXECUTABLE=/usr/local/bin/python","PATH=/usr/bin"]`
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			io.WriteString(stdout, mockResp)
			return nil
		}

		found, err := handler.HasEnvVarWithPrefix("", "ASTRO_AGENT_CLIENT_PROCESS_SPAWNER")
		s.NoError(err)
		s.True(found)
	})

	s.Run("prefix absent", func() {
		mockResp := `["PATH=/usr/bin"]`
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			io.WriteString(stdout, mockResp)
			return nil
		}

		found, err := handler.HasEnvVarWithPrefix("", "ASTRO_AGENT_CLIENT_PROCESS_SPAWNER")
		s.NoError(err)
		s.False(found)
	})

	s.Run("altImageName overrides imageName", func() {
		mockResp := `[]`
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "alt-image")
			io.WriteString(stdout, mockResp)
			return nil
		}

		found, err := handler.HasEnvVarWithPrefix("alt-image", "ASTRO_AGENT_CLIENT_PROCESS_SPAWNER")
		s.NoError(err)
		s.False(found)
	})

	s.Run("cmdExec error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			return errMockDocker
		}

		_, err := handler.HasEnvVarWithPrefix("", "ASTRO_AGENT_CLIENT_PROCESS_SPAWNER")
		s.ErrorIs(err, errMockDocker)
	})

	s.Run("cmdExec failure", func() {
		mockErrResp := "test-err-response"
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			io.WriteString(stderr, mockErrResp)
			return nil
		}

		_, err := handler.HasEnvVarWithPrefix("", "ASTRO_AGENT_CLIENT_PROCESS_SPAWNER")
		s.ErrorIs(err, errGetImageEnv)
	})
}

func (s *Suite) TestDockerImageListLabel() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("success", func() {
		mockResp := `{"test-label": "test-val"}`
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			io.WriteString(stdout, mockResp)
			return nil
		}

		resp, err := handler.ListLabels()
		s.NoError(err)
		s.Equal(map[string]string{"test-label": "test-val"}, resp)
	})

	s.Run("cmdExec error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			return errMockDocker
		}

		_, err := handler.ListLabels()
		s.ErrorIs(err, errMockDocker)
	})

	s.Run("cmdExec failure", func() {
		mockErrResp := "test-err-response"
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			io.WriteString(stderr, mockErrResp)
			return nil
		}

		_, err := handler.ListLabels()
		s.ErrorIs(err, errGetImageLabel)
	})
}

func (s *Suite) TestDoesImageExist() {
	handler := DockerImage{
		imageName: "testing",
	}
	testImage := "image"

	s.Run("success", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			return nil
		}

		err := handler.DoesImageExist(testImage)
		s.NoError(err)
	})

	s.Run("cmdExec error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args, "inspect")
			return errMockDocker
		}

		err := handler.DoesImageExist(testImage)
		s.ErrorIs(err, errMockDocker)
	})
}

func (s *Suite) TestDockerTagLocalImage() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("rename local image success", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		err := handler.TagLocalImage("custom-image")
		s.NoError(err)
	})

	s.Run("rename local image error", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return errMock
		}
		err := handler.TagLocalImage("custom-image")
		s.Contains(err.Error(), errMock.Error())
	})
}

func (s *Suite) TestExecCmd() {
	s.Run("success", func() {
		stdout := new(bytes.Buffer)
		stderr := new(bytes.Buffer)
		err := cmdExec("test", stdout, stderr, "-f", "docker_image_test.go")
		s.NoError(err)
		s.Empty(stdout.String())
		s.Empty(stderr.String())
	})

	s.Run("invalid cmd", func() {
		stdout := new(bytes.Buffer)
		stderr := new(bytes.Buffer)
		err := cmdExec("invalid-cmd", stdout, stderr)
		s.Contains(err.Error(), "failed to find the invalid-cmd command")
	})
}

func (s *Suite) TestExecCmdWithStdin() {
	s.Run("success", func() {
		stdout := new(bytes.Buffer)
		stderr := new(bytes.Buffer)
		err := cmdExecWithStdin("cat", "s3cr3t", stdout, stderr)
		s.NoError(err)
		s.Equal("s3cr3t", stdout.String())
		s.Empty(stderr.String())
	})

	s.Run("invalid cmd", func() {
		err := cmdExecWithStdin("invalid-cmd", "", nil, nil)
		s.Contains(err.Error(), "failed to find the invalid-cmd command")
	})

	s.Run("cmd failure", func() {
		stdout := new(bytes.Buffer)
		stderr := new(bytes.Buffer)
		err := cmdExecWithStdin("test", "", stdout, stderr, "-f", "does-not-exist")
		s.Contains(err.Error(), "failed to execute cmd")
	})
}

func (s *Suite) TestPushWithCLI() {
	s.Run("success", func() {
		var gotStdin string
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			s.Equal("docker", cmd)
			s.Contains(args, "login")
			gotStdin = stdin
			return nil
		}
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains([]string{"push", "rmi"}, args[0])
			return nil
		}
		err := pushWithCLI(&types.AuthConfig{Username: "testing", Password: "pass"}, "test")
		s.NoError(err)
		s.Equal("pass", gotStdin, "password must reach login via stdin, not a shell string")
	})

	s.Run("success with password containing shell metacharacters", func() {
		const trickyPass = `p$(whoami)"'` + "`id`"
		var gotCmd, gotStdin string
		var gotArgs []string
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			gotCmd, gotStdin, gotArgs = cmd, stdin, args
			return nil
		}
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}
		err := pushWithCLI(&types.AuthConfig{Username: "testing", Password: trickyPass}, "test")
		s.NoError(err)
		s.Equal(trickyPass, gotStdin, "password must reach the login command unmodified, not interpolated into a shell string")
		// No ServerAddress: no registry argument, so the runtime's default,
		// as when this was a shell string; not a literal "".
		empty := ""
		s.assertStdinLogin(gotCmd, gotArgs, "testing", &empty, trickyPass)
	})

	s.Run("exec failure", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			s.Contains(args[0], "push")
			return errMockDocker
		}
		err := pushWithCLI(&types.AuthConfig{}, "test")
		s.ErrorIs(err, errMockDocker)
	})

	s.Run("login exec failure", func() {
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			s.Equal("docker", cmd)
			return errMockDocker
		}
		err := pushWithCLI(&types.AuthConfig{Username: "testing"}, "test")
		s.ErrorIs(err, errMockDocker)
	})
}

func (s *Suite) TestDockerImageRun() {
	handler := DockerImage{
		imageName: "testing",
	}

	cwd, err := os.Getwd()
	s.NoError(err)

	dockerIgnoreFile := cwd + "/.dockerignore"
	fileutil.WriteStringToFile(dockerIgnoreFile, "")
	defer afero.NewOsFs().Remove(dockerIgnoreFile)

	s.Run("run success without container", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			if args[0] == "run" {
				expectedArgs := []string{
					"run_dag",
					"./dags/", "",
					"./", "--verbose",
				}
				for i := 0; i < 5; i++ {
					if expectedArgs[i] != args[i+15] {
						fmt.Println(args[i+15])
						fmt.Println(expectedArgs[i])
						return errMock // Elements from index 0 to 4 in slice1 are not equal to elements from index 5 to 9 in slice2
					}
				}
			}

			return nil
		}

		err = handler.RunDAG("", "./testfiles/airflow_settings.yaml", "", "", "", "", true)
		s.NoError(err)
	})

	s.Run("run success with container", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}

		err = handler.RunDAG("", "./testfiles/airflow_settings_invalid.yaml", "", "test-container", "", "", true)
		s.NoError(err)
	})

	s.Run("run error without container", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			return errExecMock
		}

		err = handler.RunDAG("", "./testfiles/airflow_settings.yaml", "", "", "", "", true)
		s.Contains(err.Error(), errExecMock.Error())
	})
}

func (s *Suite) TestDockerImagePush403Error() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("403 error with helpful message after both methods fail", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			if args[0] == "tag" {
				return nil
			}
			if args[0] == "push" {
				return fmt.Errorf("Error response from daemon: authentication required")
			}
			return nil
		}

		// the bash-less fallback logs in via cmdExecWithStdin; without this stub
		// the test would invoke the real container runtime
		cmdExecWithStdin = func(cmd, stdin string, stdout, stderr io.Writer, args ...string) error {
			return nil
		}

		displayJSONMessagesToStream = func(_ io.ReadCloser, _ func(jsonmessage.JSONMessage)) error {
			return fmt.Errorf("Error response from daemon: authentication required")
		}

		_, err := handler.Push("test", "test-username", "test", false)
		s.Error(err)
		s.Contains(err.Error(), "This commonly occurs due to:")
		s.Contains(err.Error(), "docker logout")
		s.Contains(err.Error(), "containerd snapshotter")
		s.Contains(err.Error(), "https://support.astronomer.io/hc/en-us/articles/41427905156243-403-errors-on-image-push")
	})

	s.Run("403 forbidden error from pushWithCLI fallback", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			if args[0] == "tag" {
				return nil
			}
			if args[0] == "push" {
				return fmt.Errorf("denied: access forbidden")
			}
			return nil
		}

		displayJSONMessagesToStream = func(_ io.ReadCloser, _ func(jsonmessage.JSONMessage)) error {
			return fmt.Errorf("client error")
		}

		_, err := handler.Push("test", "", "", false)
		s.Error(err)
		s.Contains(err.Error(), "authentication error (403 Forbidden)")
	})

	s.Run("non-403 error should not trigger enhanced message", func() {
		cmdExec = func(cmd string, stdout, stderr io.Writer, args ...string) error {
			if args[0] == "tag" {
				return nil
			}
			if args[0] == "push" {
				return fmt.Errorf("network timeout")
			}
			return nil
		}

		displayJSONMessagesToStream = func(_ io.ReadCloser, _ func(jsonmessage.JSONMessage)) error {
			return fmt.Errorf("network error")
		}

		_, err := handler.Push("test", "", "", false)
		s.Error(err)
		s.NotContains(err.Error(), "This commonly occurs due to:")
		s.Contains(err.Error(), "network timeout")
	})
}

func (s *Suite) TestIs403Error() {
	testCases := []struct {
		name        string
		err         error
		expected403 bool
	}{
		{"403 status", fmt.Errorf("HTTP 403 Forbidden"), true},
		{"forbidden text", fmt.Errorf("access forbidden"), true},
		{"authentication required", fmt.Errorf("authentication required"), true},
		{"unauthorized should not match anymore", fmt.Errorf("unauthorized access"), false},
		{"case insensitive 403", fmt.Errorf("HTTP 403 FORBIDDEN"), true},
		{"case insensitive forbidden", fmt.Errorf("ACCESS FORBIDDEN"), true},
		{"regular error", fmt.Errorf("network timeout"), false},
		{"nil error", nil, false},
		{"empty error", fmt.Errorf(""), false},
		{"404 error should not match", fmt.Errorf("HTTP 404 Not Found"), false},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			result := is403Error(tc.err)
			s.Equal(tc.expected403, result, "Expected is403Error(%v) to be %v", tc.err, tc.expected403)
		})
	}
}

func (s *Suite) TestDockerImageGetRegistryToAuth() {
	handler := DockerImage{
		imageName: "testing",
	}

	s.Run("standard format", func() {
		// Initialize cloud config for non-localhost tests
		testUtil.InitTestConfig(testUtil.CloudPlatform)

		imageName := "registry.com/namespace/repo:tag"
		expected := "registry.com"

		registry, err := handler.getRegistryToAuth(imageName)
		s.NoError(err)
		s.Equal(expected, registry)
	})

	s.Run("ECR format", func() {
		// Initialize cloud config for non-localhost tests
		testUtil.InitTestConfig(testUtil.CloudPlatform)

		imageName := "123456789012.dkr.ecr.us-west-2.amazonaws.com/my-repo:tag"
		expected := "123456789012.dkr.ecr.us-west-2.amazonaws.com"

		registry, err := handler.getRegistryToAuth(imageName)
		s.NoError(err)
		s.Equal(expected, registry)
	})

	s.Run("localhost domain uses local registry", func() {
		// Initialize localhost config
		testUtil.InitTestConfig("localhost")

		imageName := "any-image:tag"

		registry, err := handler.getRegistryToAuth(imageName)
		s.NoError(err)
		// The localhost config should return the local registry
		s.Contains(registry, "localhost")
	})

	s.Run("invalid format - no slash", func() {
		// Initialize cloud config for non-localhost tests
		testUtil.InitTestConfig(testUtil.CloudPlatform)

		imageName := "my-repo:tag"

		_, err := handler.getRegistryToAuth(imageName)
		s.Error(err)
		s.Contains(err.Error(), "internal logic error")
	})

	s.Run("invalid format - empty image name", func() {
		// Initialize cloud config for non-localhost tests
		testUtil.InitTestConfig(testUtil.CloudPlatform)

		imageName := ""

		_, err := handler.getRegistryToAuth(imageName)
		s.Error(err)
	})

	// Restore test config for remaining tests
	testUtil.InitTestConfig(testUtil.LocalPlatform)
}
