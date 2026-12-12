from __future__ import annotations

import json
import sys
from collections.abc import Callable
from typing import TextIO, TypeVar

import click

from taskagent_cli import __version__
from taskagent_cli.config import write_config
from taskagent_cli.errors import (
    ApiClientError,
    ApiServerError,
    NetworkError,
    TaskAgentError,
)
from taskagent_cli.format import (
    print_json,
    render_auth_key_detail,
    render_project_detail,
    render_project_table,
    render_task_detail,
    render_task_table,
)


class ErrorHandler(click.Group):
    """Custom Click group to handle TaskAgentError exceptions."""

    def invoke(self, ctx: click.Context) -> None:
        """Override invoke to catch TaskAgentError."""
        try:
            super().invoke(ctx)
        except (ApiClientError, ApiServerError, NetworkError) as e:
            click.echo(e.message, err=True)
            ctx.exit(e.exit_code)
        except TaskAgentError as e:
            click.echo(e.message, err=True)
            ctx.exit(e.exit_code)


@click.group(cls=ErrorHandler, invoke_without_command=True)
@click.option("--version", is_flag=True, help="Show version and exit.")
@click.pass_context
def main(ctx: click.Context, version: bool) -> None:
    """TaskAgent CLI - AI-agent-native task tracker."""
    if version:
        click.echo(__version__)
        ctx.exit(0)

    if ctx.invoked_subcommand is None:
        click.echo(ctx.get_help())
        ctx.exit(2)


@main.command()
@click.option("--server", required=True, help="TaskAgent server URL.")
@click.option("--key", help="API key (or - to read from stdin).")
def login(server: str, key: str | None) -> None:
    """Log in to TaskAgent server."""
    if key is None:
        raise click.UsageError("--key is required")

    if key == "-":
        key = click.prompt("Enter API key", hide_input=True)

    write_config(server, key)
    click.echo("Logged in successfully.", err=True)


F = TypeVar("F", bound=Callable[..., object])


def format_option(default: str = "json") -> Callable[[F], F]:
    """Reusable Click option for output format."""
    return click.option(
        "--format",
        "output_format",
        type=click.Choice(["json", "human"]),
        default=default,
        help="Output format.",
    )


@main.command()
@format_option()
def whoami(output_format: str) -> None:
    """Display current user/key information."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("GET", "/auth/me")
    if output_format == "human":
        click.echo(render_auth_key_detail([result]))
    else:
        print_json(result)


@main.group()
def projects() -> None:
    """Manage projects."""
    pass


@projects.command(name="list")
@format_option()
def projects_list(output_format: str) -> None:
    """List projects."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("GET", "/projects")
    if output_format == "human":
        click.echo(render_project_table(result or []))
    else:
        print_json(result or [])


@projects.command(name="create")
@click.option("--name", required=True, help="Project name")
@click.option("--description", help="Project description")
def projects_create(name: str, description: str | None) -> None:
    """Create a project."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json

    config = load_config()
    require_auth_config(config)

    payload: dict[str, str | None] = {"name": name}
    if description is not None:
        payload["description"] = description

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("POST", "/projects", json=payload)
    print_json(result)


@projects.command(name="show")
@click.argument("project_id")
@format_option()
def projects_show(project_id: str, output_format: str) -> None:
    """Show project details."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("GET", f"/projects/{project_id}")
    if output_format == "human":
        click.echo(render_project_detail(result or {}))
    else:
        print_json(result)


@projects.command(name="update")
@click.argument("project_id")
@click.option("--name", help="New project name")
@click.option("--description", help="New project description")
def projects_update(project_id: str, name: str | None, description: str | None) -> None:
    """Update a project."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json

    if not name and not description:
        raise click.UsageError("At least one of --name or --description is required")

    config = load_config()
    require_auth_config(config)

    payload: dict[str, str] = {}
    if name is not None:
        payload["name"] = name
    if description is not None:
        payload["description"] = description

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("PUT", f"/projects/{project_id}", json=payload)
    print_json(result)


@projects.command(name="delete")
@click.argument("project_id")
def projects_delete(project_id: str) -> None:
    """Delete a project."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("DELETE", f"/projects/{project_id}")
    if result is not None:
        print_json(result)


@main.command()
@click.option("--title", required=True, help="Task title")
@click.option("--project", required=True, help="Project ID or name")
@click.option("--description", help="Task description")
@click.option("--tags", help="Comma-separated tags")
@click.option(
    "--create-key", help="Stable feedback identifier for retries in this project"
)
def add(
    title: str,
    project: str,
    description: str | None,
    tags: str | None,
    create_key: str | None,
) -> None:
    """Add a new task."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json
    from taskagent_cli.models import parse_tags, resolve_project_id

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    project_id = resolve_project_id(client, project)

    payload: dict[str, str | list[str]] = {
        "title": title,
        "project_id": project_id,
    }
    if create_key is not None:
        payload["create_key"] = create_key
    if description is not None:
        payload["description"] = description
    if tags is not None:
        payload["tags"] = parse_tags(tags)

    result = client.request("POST", "/tasks", json=payload)
    print_json(result)


@main.command(name="list")
@click.option(
    "--query",
    help="Linked PAJ number, Linear issue URL or text across tasks and sources",
)
@click.option("--project", help="Filter by project ID or name")
@click.option("--status", help="Filter by task status")
@click.option("--limit", type=int, help="Limit number of results")
@click.option("--offset", type=int, help="Offset for pagination")
@format_option()
def task_list(
    query: str | None,
    project: str | None,
    status: str | None,
    limit: int | None,
    offset: int | None,
    output_format: str,
) -> None:
    """List tasks."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.models import VALID_STATUSES, is_valid_status, resolve_project_id

    if status is not None and not is_valid_status(status):
        raise click.UsageError(
            f"Invalid status: {status} (must be one of: {', '.join(VALID_STATUSES)})"
        )

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)

    params: dict[str, str | int] = {}
    if query is not None:
        params["query"] = query
    if project is not None:
        project_id = resolve_project_id(client, project)
        params["project_id"] = project_id
    if status is not None:
        params["status"] = status
    if limit is not None:
        params["limit"] = limit
    if offset is not None:
        params["offset"] = offset

    result = client.request("GET", "/tasks", params=params)
    if output_format == "human":
        click.echo(render_task_table(result or []))
    else:
        print_json(result or [])


@main.command()
@click.argument("task_id")
@format_option()
def show(task_id: str, output_format: str) -> None:
    """Show task details."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("GET", f"/tasks/{task_id}")
    if output_format == "human":
        click.echo(render_task_detail(result or {}))
    else:
        print_json(result)


@main.command()
@click.argument("task_id")
@click.option("--title", help="New task title")
@click.option("--description", help="New task description")
@click.option("--tags", help="New comma-separated tags")
@click.option("--expect-version", required=True, type=click.IntRange(min=1))
def update(
    task_id: str,
    title: str | None,
    description: str | None,
    tags: str | None,
    expect_version: int,
) -> None:
    """Update a task. Only the given fields change."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json
    from taskagent_cli.models import parse_tags

    if not title and not description and not tags:
        raise click.UsageError(
            "At least one of --title, --description, or --tags is required"
        )

    config = load_config()
    require_auth_config(config)

    payload: dict[str, str | int | list[str]] = {"version": expect_version}
    if title is not None:
        payload["title"] = title
    if description is not None:
        payload["description"] = description
    if tags is not None:
        payload["tags"] = parse_tags(tags)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("PUT", f"/tasks/{task_id}", json=payload)
    print_json(result)


@main.command()
@click.argument("task_id")
def delete(task_id: str) -> None:
    """Delete a task."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("DELETE", f"/tasks/{task_id}")
    if result is not None:
        print_json(result)


@main.command()
@click.argument("task_id")
@click.argument("status")
@click.option("--expect-version", required=True, type=click.IntRange(min=1))
def move(task_id: str, status: str, expect_version: int) -> None:
    """Move a task to a different status."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json
    from taskagent_cli.models import VALID_STATUSES, is_valid_status

    if not is_valid_status(status):
        raise click.UsageError(
            f"invalid status: {status} (must be one of: {', '.join(VALID_STATUSES)})"
        )

    config = load_config()
    require_auth_config(config)

    payload = {"status": status, "version": expect_version}
    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    result = client.request("PATCH", f"/tasks/{task_id}/move", json=payload)
    print_json(result)


@main.command()
@click.argument("task_id")
@click.option("--expect-version", required=True, type=click.IntRange(min=1))
def claim(task_id: str, expect_version: int) -> None:
    """Claim an unowned task as the current user."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)
    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    print_json(
        client.request(
            "POST", f"/tasks/{task_id}/claim", json={"version": expect_version}
        )
    )


@main.command()
@click.argument("task_id")
@click.argument("owner")
@click.option("--expect-version", required=True, type=click.IntRange(min=1))
def transfer(task_id: str, owner: str, expect_version: int) -> None:
    """Transfer a claim to another writer as its owner or a project admin."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)
    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    print_json(
        client.request(
            "POST",
            f"/tasks/{task_id}/transfer",
            json={"owner": owner, "version": expect_version},
        )
    )


@main.command()
@click.argument("task_id")
@click.option(
    "--file",
    "change",
    type=click.File("r"),
    help="Apply JSON containing version and either plan or record. Use - for stdin.",
)
def handoff(task_id: str, change: TextIO | None) -> None:
    """Read the handoff, replace its plan or append a keyed record."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config

    config = load_config()
    require_auth_config(config)
    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    path = f"/tasks/{task_id}/handoff"
    if change is None:
        print_json(client.request("GET", path))
        return
    try:
        payload = json.load(change)
    except json.JSONDecodeError as exc:
        raise click.BadParameter(str(exc), param_hint="--file") from exc
    print_json(client.request("PUT", path, json=payload))


@main.command()
@click.argument("task_id")
def history(task_id: str) -> None:
    """Show who changed a task, when, and what changed."""
    from taskagent_cli.api import TaskAgentClient
    from taskagent_cli.config import load_config, require_auth_config
    from taskagent_cli.format import print_json

    config = load_config()
    require_auth_config(config)

    client = TaskAgentClient(config.server, config.api_key, config.timeout)
    print_json(client.request("GET", f"/tasks/{task_id}/history"))


@main.command()
@click.argument("shell", type=click.Choice(["bash", "zsh", "fish"]))
def completion(shell: str) -> None:
    """Generate shell completion script."""
    if shell == "bash":
        click.echo(
            "# Bash completion for taskagent CLI\n"
            'eval "$(_TASKAGENT_COMPLETE=bash_source taskagent)"\n'
        )
    elif shell == "zsh":
        click.echo(
            '# Zsh completion for taskagent CLI\neval "$(_TASKAGENT_COMPLETE=zsh_source taskagent)"\n'
        )
    elif shell == "fish":
        click.echo(
            "# Fish completion for taskagent CLI\n"
            "eval (env _TASKAGENT_COMPLETE=fish_source taskagent)\n"
        )


def run() -> None:
    """Run the CLI with proper error handling."""
    try:
        main()
    except TaskAgentError as e:
        click.echo(e.message, err=True)
        sys.exit(e.exit_code)


if __name__ == "__main__":
    run()
