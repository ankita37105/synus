import json

from agent.vault_signup_classifier import (
    SIGNUP_FILL_JS,
    SIGNUP_SNAPSHOT_JS,
    build_signup_fill_js,
    build_signup_fills,
    build_signup_snapshot_js,
    classify_signup_form,
    parse_signup_snapshot,
)


def c(index, type="text", name="", label="", form=0, autocomplete="", **extra):
    return {"index": index, "type": type, "name": name, "label": label, "formIndex": form,
            "autocomplete": autocomplete, **extra}


def idx(f):
    return f.control.index


def test_email_password_confirm():
    raw = json.dumps([
        c(0, "email", "email", "Email"),
        c(1, "password", "password", "Password"),
        c(2, "password", "password_confirmation", "Confirm password"),
    ])
    form = classify_signup_form(raw)
    assert idx(form.username) == 0
    assert [idx(p) for p in form.passwords] == [1, 2]
    assert form.form_index == 0


def test_username_email_password_prefers_email():
    form = classify_signup_form([
        c(0, "text", "username", "Username"),
        c(1, "email", "email", "Email"),
        c(2, "password", "pw", "Password"),
    ])
    assert idx(form.username) == 1
    assert [idx(p) for p in form.passwords] == [2]


def test_autocomplete_new_password_single_and_text_type():
    form = classify_signup_form([
        c(0, "text", "u", "", autocomplete="username"),
        c(1, "text", "pw", "", autocomplete="new-password"),
    ])
    assert idx(form.username) == 0 and [idx(p) for p in form.passwords] == [1]


def test_confirm_first_in_dom_still_puts_new_first():
    form = classify_signup_form([
        c(0, "password", "pw2", "Repeat password"),
        c(1, "password", "pw", "Password"),
    ])
    assert [idx(p) for p in form.passwords] == [1, 0]


def test_login_and_signup_on_same_page():
    raw = [
        c(0, "email", "login_email", "Email", form=0),
        c(1, "password", "login_pw", "Password", form=0, autocomplete="current-password"),
        c(2, "text", "name", "First name", form=1),
        c(3, "email", "email", "Email", form=1),
        c(4, "password", "pw", "Password", form=1, autocomplete="new-password"),
        c(5, "password", "pw2", "Confirm password", form=1),
    ]
    form = classify_signup_form(raw)
    assert form.form_index == 1
    assert idx(form.username) == 3
    assert [idx(p) for p in form.passwords] == [4, 5]


def test_signup_form_listed_before_login_form():
    raw = [
        c(0, "email", "e", "Email", form=0),
        c(1, "password", "p", "Password", form=0),
        c(2, "password", "p2", "Confirm", form=0),
        c(3, "email", "e", "Email", form=1),
        c(4, "password", "p", "Password", form=1, autocomplete="current-password"),
    ]
    assert classify_signup_form(raw).form_index == 0


def test_plain_login_only_is_not_signup():
    raw = [c(0, "email", "e", "Email"), c(1, "password", "p", "Password", autocomplete="current-password")]
    assert classify_signup_form(raw) is None


def test_change_password_drops_current():
    form = classify_signup_form([
        c(0, "password", "old", "Current password", autocomplete="current-password"),
        c(1, "password", "new", "New password", autocomplete="new-password"),
        c(2, "password", "new2", "Confirm new password"),
    ])
    assert [idx(p) for p in form.passwords] == [1, 2]


def test_rules_captured():
    form = classify_signup_form(json.dumps([
        c(0, "email", "e", "Email"),
        c(1, "password", "p", "Password", minLength=10, maxLength=32, pattern="[A-Za-z0-9]+",
          passwordrules="minlength: 10; required: lower, upper; required: digit;"),
    ]))
    p = form.passwords[0]
    assert (p.minlength, p.maxlength, p.pattern) == (10, 32, "[A-Za-z0-9]+")
    assert p.passwordrules.startswith("minlength: 10")


def test_maxlength_defaults():
    form = classify_signup_form([c(0, "password", "p", "Password", maxLength=20)])
    p = form.passwords[0]
    assert p.maxlength == 20 and p.minlength is None and p.pattern is None and p.passwordrules is None
    assert form.username is None


def test_no_password_field_and_garbage():
    assert classify_signup_form([c(0, "email", "e", "Email")]) is None
    assert classify_signup_form("not json") is None
    assert classify_signup_form(None) is None
    assert classify_signup_form("[]") is None


def test_otp_and_name_fields_not_username():
    form = classify_signup_form([
        c(0, "text", "firstname", "First name"),
        c(1, "text", "otp", "Code", autocomplete="one-time-code"),
        c(2, "password", "p", "Password", autocomplete="new-password"),
    ])
    assert form.username is None


def test_parse_pairs():
    pairs = parse_signup_snapshot(json.dumps([c(0, "password", "p", "P", minLength=8)]))
    ctrl, extras = pairs[0]
    assert ctrl.type == "password" and extras["minlength"] == 8 and extras["passwordrules"] is None


def test_build_fills():
    form = classify_signup_form([
        c(0, "email", "e", "Email"), c(1, "password", "p", "Password"), c(2, "password", "p2", "Confirm"),
    ])
    fills = build_signup_fills(form, "s3cret", "a@b.co")
    assert fills == [
        {"index": 0, "token": "email", "value": "a@b.co"},
        {"index": 1, "token": "new-password", "value": "s3cret"},
        {"index": 2, "token": "new-password", "value": "s3cret"},
    ]
    assert [f["index"] for f in build_signup_fills(form, "s3cret", None)] == [1, 2]
    assert build_signup_fills(form, "", "a@b.co") == []


def test_js_helpers():
    for needle in ("minLength", "passwordrules", "pattern", "__NONCE__"):
        assert needle in SIGNUP_SNAPSHOT_JS
    assert '"n1"' in build_signup_snapshot_js("n1")
    assert "__NONCE__" in SIGNUP_FILL_JS
    js = build_signup_fill_js([{"index": 1, "token": "new-password", "value": "pw"}], "https://x.io", "n1")
    assert "https://x.io" in js and "__FILLS__" not in js and "InputEvent" in js
