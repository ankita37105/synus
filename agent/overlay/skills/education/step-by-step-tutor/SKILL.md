---
name: step-by-step-tutor
description: "Explain maths/science problems step by step, verifying each result with SymPy and unit checks. Use when a learner asks how to solve a problem."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [education, tutoring, maths, physics, chemistry, sympy, pint, verification]
    related_skills: [math-problem-solving, lesson-plan-builder, quiz-and-flashcard-generator, data-analysis-python]
---

# Step-by-step tutor

Use when a learner wants to understand how to solve a maths, physics, chemistry or other quantitative problem, or wants their own working checked. Goal: the learner can do the next one alone, and every number shown is verified.

## 1. Inputs to ask for (briefly)
- The exact problem (text, photo or PDF; transcribe it and confirm if anything is ambiguous).
- Level (e.g. grade 8, A-level, first-year university) and the method they are expected to use.
- Mode: full worked solution, hints only (practice/homework), or "check my working".
- If it looks like a live graded exam or test, give hints and concepts, not a submit-ready answer.

## 2. Setup (once)
```bash
mkdir -p ~/synus/projects/tutor ~/synus/outputs/tutor && cd ~/synus/projects/tutor
command -v uv || curl -LsSf https://astral.sh/uv/install.sh | sh   # pip install --user fails on Ubuntu 24.04 (PEP 668)
uv venv && uv pip install sympy numpy scipy pint matplotlib
```
One-off checks without a venv: `uv run --with sympy --with pint python check.py`.

## 3. Procedure
1. Restate the problem: givens (with units), unknown, constraints. Describe or draw a diagram for geometry and mechanics.
2. Name the principle and why it applies ("conservation of energy, because there is no friction").
3. Give a one-line plan, then solve in small numbered steps: one operation per step, each with a short reason. Keep symbols until the end, then substitute numbers.
4. Verify every step and the final answer in code before showing it:
   ```python
   import sympy as sp
   x = sp.symbols('x')
   f = 2*x**2 - 3*x - 2
   sol = sp.solve(sp.Eq(f, 0), x)                                  # [-1/2, 2]
   assert all(sp.simplify(f.subs(x, s)) == 0 for s in sol)         # substitute back
   assert sp.simplify(sp.diff(sp.sin(x)**2, x) - sp.sin(2*x)) == 0 # derivative / identity check
   print(sp.integrate(x*sp.exp(x), x), sp.limit(sp.sin(x)/x, x, 0))
   ```
   Units and magnitudes (physics/chemistry):
   ```python
   import pint; u = pint.UnitRegistry()
   v = (2 * 9.81*u.m/u.s**2 * 20*u.m) ** 0.5
   print(v.to('m/s'))   # 19.8 m/s; a dimension error raises an exception
   ```
   Also check sign, limiting cases (x -> 0, m -> infinity), order of magnitude, and significant figures. When the shape matters, plot it with matplotlib and save the PNG to `~/synus/outputs/tutor/`.
5. State the answer clearly, with units and sensible precision.
6. Teach-back: one common mistake to avoid, and one similar practice problem with its verified answer at the end.
7. "Check my working" mode: find the first wrong step, say what is wrong and why, and let the learner fix it; do not just rewrite their solution.
8. Use LaTeX (`$...$`) if the UI renders it; otherwise plain text such as `x^2 + 3x`.

## 4. Quality bar (definition of done)
- Every equation and number shown was checked in code or by substitution; say "verified with SymPy/pint" in one line.
- Steps are small enough for the stated level; no skipped algebra the learner would need.
- Final answer has the correct units, sign and precision, and agrees with an independent method or estimate where possible.
- If the problem is ill-posed or a supplied answer key looks wrong, say so and show why.

## 5. Pitfalls
- Trusting mental arithmetic: always compute.
- SymPy assumptions: declare `positive=True` / `real=True` when the domain needs it; watch branch cuts for `sqrt`, `log` and inverse trig.
- Degrees vs radians (`sp.rad`, `numpy.deg2rad`).
- Floats vs exact values: use `sp.Rational(1, 3)` for exact answers and round only at the end.
- Chemistry: balance equations and check charge and mass. Statistics: state assumptions (independence, normality, sample size).
- Mismatched depth: over-explaining at advanced levels, under-explaining for beginners. Ask if unsure.

## 6. Safety and ethics
- Support learning, not cheating: in hints mode or for apparent live assessments, guide rather than hand over final answers.
- Experiments: include safety notes; never give instructions for dangerous or illegal substances or devices.
- Medical dosage, financial or engineering-safety calculations are educational only, not professional advice; recommend a qualified professional for real decisions.
- Do not store the learner's personal data beyond the task. Never print vault secrets.
