# Configuration syntax

Goplum uses a custom configuration syntax, designed to be concise yet
flexible and readable.

## Components

### Blocks

```goplum
{
  # <Assignments>
}
```

A block is a group of [Assignments](#assignments), contained within braces. Three
types of special blocks exist: [Defaults](#defaults),
[Named blocks (checks and alerts)](#named-blocks-checks-alerts-and-groups),
and [Typed blocks (plugins)](#typed-blocks-plugins).
These have keywords to identify them, and checks/alerts/plugins have some
additional metadata prior to the block opening.

#### Defaults

```goplum
defaults {
  # <Assignments>
}
```

The defaults block allows you to set default values for common check
settings. The defaults block can only exist at the top-level of the
main configuration file, not in [included files](#includes).

#### Named blocks (checks, alerts, and groups)

```goplum
alert <identifier> "<name>" {
  # <Assignments>
}

check <identifier> "<name>" {
  # <Assignments>
}

group "<name>" {
  # <Assignments>
  # Optional nested defaults block
  defaults {
    # <Assignments>
  }
}
```

The alert and check blocks require an [Identifier](#identifier) (the type of the
alert or check, including the plugin name) and a name. The name must
be unique for the type of block (check/alert).

The group block requires only a name and is used for organizing checks
and preventing alert storms. Groups can contain a nested defaults block
that applies to all checks within the group.

All named blocks can exist only at the top-level of the configuration file.

#### Typed blocks (plugins)

```goplum
plugin <identifier> {
  # <Assignments>
}
```

The plugin block requires an [Identifier](#identifier) that identifies the plugin
being configured. They can exist only at the top-level of the
configuration file, and each plugin can be configured by only one block.

### Assignments

#### Simple assignment

```goplum
identifier = "value"
identifier = 42
identifier = 1.2345
identifier = 3d2h1m
identifier = true
identifier = ["a", "b", "c", "d"]
```

Simple assignments consist of an [Identifier](#identifier), the `=` symbol, and a value.
The types of allowed values are explained in the [Data types](#data-types) section.

#### Block assignment

```goplum
identifier {
  # <Assignments>
}
```

More complex configuration may require nested blocks. This may be to group related
options together, or when the same information has to be collected multiple times.
These consist of the [Identifier](#identifier) and then a simple block containing further
assignments. Block assignments can be infinitely nested but plugin authors should
avoid requiring configuration to be layered too deeply.

### Includes

```goplum
include "conf.d/*.conf"
```

The main configuration file can include other files. `include` takes a quoted
glob pattern, resolved relative to the directory of the main configuration
file. Matching files are loaded in sorted order, and `include` can be used
several times.

A pattern containing wildcards may match nothing (e.g. an empty directory),
but a plain path must be an existing file. Wildcards never match the main
configuration file itself.

Included files may contain checks, alerts, groups and plugins, but not
`defaults` or `include`. All files are read before anything is configured,
so a check can refer to alerts and groups from any file.

### Miscellaneous

#### Identifier

Identifiers are unquoted strings consisting of letters, digits, dots and
underscores. They must start with a letter.
They refer to variables and types provided by goplum plugins.

#### Keywords

A keyword is an [Identifier](#identifier) with special meaning to the configuration
system. It may only be used where prescribed in this guide. Current keywords
are:

* `defaults`
* `alert`
* `check`
* `plugin`
* `group`
* `include`
* `yes`
* `no`
* `on`
* `off`
* `true`
* `false`

#### Whitespace

The goplum configuration format ignores all whitespace except for
terminating [Comments](#comments), but it is strongly recommended to only have
one assignment per line and to indent the content of blocks, for
readability and debugging purposes.

#### Comments

Comments can exist at the top-level of the configuration file or within [Blocks](#blocks).
Comments start with a `#` and run to the end of the line. Note that comments
can't exist inside [Assignments](#assignments).

## Data types

The following data types can be used in config files:

### Strings

Represented as double quoted text, e.g. `"This is a test"`.

The character `\` may be used as an escape character, e.g.: `"Bob said:\n\t\"Hello\""`.

### Durations

One or more integer numbers suffixed with units, e.g. `1d5h`. A number without
a unit isn't a valid duration.

Valid units are:

* `ms` - milliseconds
* `s` - seconds
* `m` - minutes
* `h` - hours
* `d` - days (exactly 24 hours, regardless of calendar/DST changes)
* `w` - week (exactly 7 days)

### Integers

Sequence of digits in base 10, optionally preceded by a `-`, e.g. `123456` or `-2`

### Floats

Sequence of digits in base 10 with exactly one decimal point, optionally preceded by a `-`,
e.g. `1.234`, `.1`, `1.` or `-0.5`

### Booleans

One of the keywords: `true`, `false`, `on`, `off`, or `yes`, `no`.

### Lists

Individual elements contained in square brackets, separated by commas, e.g. `["foo", "bar"]`.
A single trailing comma is allowed e.g. `[true, false,]`.

Lists may contain strings, durations, integers, floats or booleans, but the types cannot
be mixed. While goplum usually attempts to coerce types to match their target, this
doesn't happen for list elements - a list of `[1, 2, 3.0]` is not valid as it contains two
integers and a float.

If the list has a single item, it can be represented as a single value instead
(i.e., `[3.14159]` can be simplified to just `3.14159`).
