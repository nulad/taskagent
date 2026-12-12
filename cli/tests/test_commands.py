"""Tests for Click commands."""

from pathlib import Path
from unittest.mock import patch

from click.testing import CliRunner

from taskagent_cli.cli import main
from taskagent_cli.config import Config


def test_handoff_commands() -> None:
    runner = CliRunner()
    with (
        patch("taskagent_cli.api.TaskAgentClient") as client,
        patch("taskagent_cli.config.load_config") as load,
    ):
        load.return_value = Config(
            server="http://localhost:8080",
            api_key="test-key",
            timeout=10,
            home=Path.home(),
        )
        request = client.return_value.request
        request.return_value = {"version": 3}
        assert (
            runner.invoke(main, ["claim", "abc", "--expect-version", "2"]).exit_code
            == 0
        )
        request.assert_called_with("POST", "/tasks/abc/claim", json={"version": 2})
        assert (
            runner.invoke(
                main, ["transfer", "abc", "orb", "--expect-version", "3"]
            ).exit_code
            == 0
        )
        request.assert_called_with(
            "POST", "/tasks/abc/transfer", json={"version": 3, "owner": "orb"}
        )
        assert (
            runner.invoke(
                main, ["update", "abc", "--title", "New", "--expect-version", "4"]
            ).exit_code
            == 0
        )
        request.assert_called_with(
            "PUT", "/tasks/abc", json={"version": 4, "title": "New"}
        )
        assert runner.invoke(main, ["handoff", "abc"]).exit_code == 0
        request.assert_called_with("GET", "/tasks/abc/handoff")
        result = runner.invoke(
            main,
            ["handoff", "abc", "--file", "-"],
            input='{"version":3,"plan":{"acceptance":"check"}}',
        )
        assert result.exit_code == 0
        request.assert_called_with(
            "PUT",
            "/tasks/abc/handoff",
            json={"version": 3, "plan": {"acceptance": "check"}},
        )


def test_login_command() -> None:
    """Test login command."""
    runner = CliRunner()
    with patch("taskagent_cli.cli.write_config") as mock_write:
        result = runner.invoke(
            main, ["login", "--server", "http://localhost:8080", "--key", "test-key"]
        )
        assert result.exit_code == 0
        mock_write.assert_called_once_with("http://localhost:8080", "test-key")


def test_login_missing_key() -> None:
    """Test login without key."""
    runner = CliRunner()
    result = runner.invoke(main, ["login", "--server", "http://localhost:8080"])
    assert result.exit_code == 2


def test_projects_list() -> None:
    """Test projects list command."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = [{"id": "1", "name": "Project 1"}]

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(main, ["projects", "list"])
            assert result.exit_code == 0
            assert "Project 1" in result.output


def test_task_add() -> None:
    """Test task add command."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = {"id": "1", "title": "Test Task"}

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            # Use a UUID-like project ID to avoid name resolution
            result = runner.invoke(
                main,
                [
                    "add",
                    "--title",
                    "Test Task",
                    "--project",
                    "12345678-1234-1234-1234-123456789012",
                    "--create-key",
                    "demo:42",
                ],
            )
            assert result.exit_code == 0
            # Should call request once for creating the task
            assert (
                mock_client.request.call_args.kwargs["json"]["create_key"] == "demo:42"
            )


def test_task_move() -> None:
    """Test task move command."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = {"id": "1", "status": "todo"}

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(
                main, ["move", "task-1", "todo", "--expect-version", "7"]
            )
            assert result.exit_code == 0
            mock_client.request.assert_called_with(
                "PATCH", "/tasks/task-1/move", json={"version": 7, "status": "todo"}
            )


def test_version_required() -> None:
    for args in (
        ["move", "abc", "todo"],
        ["update", "abc", "--title", "New"],
        ["delete", "abc"],
    ):
        result = CliRunner().invoke(main, args)
        assert result.exit_code == 2 and "--expect-version" in result.output


def test_task_clear_close_and_delete() -> None:
    runner = CliRunner()
    with (
        patch("taskagent_cli.api.TaskAgentClient") as client,
        patch("taskagent_cli.config.load_config") as load,
    ):
        load.return_value = Config(
            server="http://localhost:8080",
            api_key="test-key",
            timeout=10,
            home=Path.home(),
        )
        request = client.return_value.request
        request.return_value = None
        for field, value in (("tags", []), ("description", "")):
            result = runner.invoke(
                main, ["update", "abc", f"--{field}", "", "--expect-version", "4"]
            )
            assert result.exit_code == 0
            request.assert_called_with(
                "PUT", "/tasks/abc", json={"version": 4, field: value}
            )
        assert (
            runner.invoke(
                main, ["move", "abc", "closed", "--expect-version", "5"]
            ).exit_code
            == 0
        )
        request.assert_called_with(
            "PATCH", "/tasks/abc/move", json={"version": 5, "status": "closed"}
        )
        assert runner.invoke(main, ["list", "--status", "closed"]).exit_code == 0
        request.assert_called_with("GET", "/tasks", params={"status": "closed"})
        result = runner.invoke(main, ["delete", "abc", "--expect-version", "6"])
        assert result.exit_code == 0 and result.output == ""
        request.assert_called_with("DELETE", "/tasks/abc", params={"version": 6})


def test_task_move_invalid_status() -> None:
    """Test task move with invalid status."""
    runner = CliRunner()
    result = runner.invoke(
        main, ["move", "task-1", "invalid-status", "--expect-version", "1"]
    )
    assert result.exit_code == 2
    assert "invalid status" in result.output.lower()


def test_completion_bash() -> None:
    """Test completion command for bash."""
    runner = CliRunner()
    result = runner.invoke(main, ["completion", "bash"])
    assert result.exit_code == 0
    assert "bash_source" in result.output


def test_completion_zsh() -> None:
    """Test completion command for zsh."""
    runner = CliRunner()
    result = runner.invoke(main, ["completion", "zsh"])
    assert result.exit_code == 0
    assert "zsh_source" in result.output


def test_completion_fish() -> None:
    """Test completion command for fish."""
    runner = CliRunner()
    result = runner.invoke(main, ["completion", "fish"])
    assert result.exit_code == 0
    assert "fish_source" in result.output


def test_projects_list_human_format() -> None:
    """Test projects list with human format."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = [
            {
                "id": "550e8400-e29b-41d4-a716-446655440000",
                "name": "Project 1",
                "created_at": "",
                "updated_at": "",
            }
        ]

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(main, ["projects", "list", "--format", "human"])
            assert result.exit_code == 0
            assert "Project 1" in result.output
            assert "550e8400" in result.output


def test_projects_show_human_format() -> None:
    """Test projects show with human format."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = {
            "id": "550e8400-e29b-41d4-a716-446655440000",
            "name": "Project 1",
            "created_at": "2024-01-01T00:00:00Z",
            "updated_at": "2024-01-02T00:00:00Z",
        }

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(
                main, ["projects", "show", "proj-1", "--format", "human"]
            )
            assert result.exit_code == 0
            assert "Project 1" in result.output
            assert "550e8400-e29b-41d4-a716-446655440000" in result.output


def test_task_list_human_format() -> None:
    """Test task list with human format."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = [
            {
                "id": "550e8400-e29b-41d4-a716-446655440000",
                "title": "Task 1",
                "status": "todo",
                "project_id": "p1",
                "updated_at": "",
            }
        ]

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(
                main,
                [
                    "list",
                    "--query",
                    "PDF edit",
                    "--status",
                    "todo",
                    "--format",
                    "human",
                ],
            )
            assert result.exit_code == 0
            mock_client.request.assert_called_once_with(
                "GET", "/tasks", params={"query": "PDF edit", "status": "todo"}
            )
            assert "Task 1" in result.output
            assert "todo" in result.output


def test_task_show_human_format() -> None:
    """Test task show with human format."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = {
            "id": "550e8400-e29b-41d4-a716-446655440000",
            "title": "Task 1",
            "status": "todo",
            "project_id": "p1",
            "created_at": "2024-01-01T00:00:00Z",
            "updated_at": "2024-01-02T00:00:00Z",
        }

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(main, ["show", "task-1", "--format", "human"])
            assert result.exit_code == 0
            assert "Task 1" in result.output
            assert "550e8400-e29b-41d4-a716-446655440000" in result.output


def test_whoami_human_format() -> None:
    """Test whoami with human format."""
    runner = CliRunner()
    with patch("taskagent_cli.api.TaskAgentClient") as mock_client_cls:
        mock_client = mock_client_cls.return_value
        mock_client.request.return_value = {
            "id": 1,
            "label": "my-key",
            "user_name": "alice",
            "created_at": "2024-01-01T00:00:00Z",
        }

        with patch("taskagent_cli.config.load_config") as mock_load:
            mock_config = Config(
                server="http://localhost:8080",
                api_key="test-key",
                timeout=10,
                home=Path.home() / ".taskagent",
            )
            mock_load.return_value = mock_config

            result = runner.invoke(main, ["whoami", "--format", "human"])
            mock_client.request.assert_called_once_with("GET", "/auth/me")
            assert result.exit_code == 0
            assert "my-key" in result.output
            assert "alice" in result.output


def test_invalid_format_flag() -> None:
    """Test that invalid format value exits with code 2."""
    runner = CliRunner()
    result = runner.invoke(main, ["projects", "list", "--format", "xml"])
    assert result.exit_code == 2
