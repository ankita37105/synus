---
name: recipe-and-meal-plan
description: "Write clear recipes, scale servings, suggest ingredient substitutions, build a weekly meal plan table and a grocery/shopping list grouped by store aisle (csv/xlsx), with allergy, diet and nutrition caveats."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [recipe, cooking, meal-plan, diet, grocery-list, nutrition, shopping-list, meal-prep, substitutions]
    related_skills: [csv-data-analysis, budget-trip-planner]
---

# Recipe and meal plan

Use for "give me a recipe for...", "scale this to 8 people", "what can I use instead of...", "plan my meals for the week", "make a grocery list", meal prep, and diet-specific plans (vegetarian, vegan, gluten-free, high-protein, low-sodium, halal, kosher, budget).

## Step 1. Inputs (infer what you can, ask only what blocks the plan)
- People and servings per meal; which meals (breakfast/lunch/dinner/snacks) and how many days.
- **Allergies and intolerances** (ask every time for a meal plan if not stated; never assume "none"), diet pattern, religious rules, foods disliked.
- Skill level, time per weeknight (e.g. 30 min), equipment (oven, air fryer, slow cooker, microwave only), budget, cuisine preferences, region/units (metric or US cups; local store names for ingredients, e.g. coriander vs cilantro, aubergine vs eggplant).
- Leftovers OK? Batch-cook day? Pantry items already on hand (subtract from the shopping list).

## Step 2. Recipe format (use for every recipe)
```
# Lemon garlic chicken traybake
Serves 4 | Prep 15 min | Cook 35 min | Total 50 min | Difficulty: easy
Contains: none of the top allergens (check stock/spice labels)  <- or list them
Diet: gluten-free, dairy-free

## Ingredients
- 800 g (1.75 lb) chicken thighs, bone-in, skin-on
- 600 g (1.3 lb) baby potatoes, halved
- 2 tbsp olive oil
- 4 garlic cloves, crushed
- 1 lemon, zested and juiced
- 1 tsp salt, 1/2 tsp black pepper

## Method
1. Heat oven to 200 C / 400 F (180 C fan). Line a large tray.
2. Toss potatoes with 1 tbsp oil and half the salt; roast 10 min.
3. ...until the chicken reaches 75 C / 165 F at the thickest part and juices run clear.

## Notes
Make ahead / storage (fridge 3 days, freezer 3 months), reheating, swaps, serving ideas.
```
Rules:
- Ingredients listed **in order of use**, with quantity + unit + item + prep ("1 onion, finely diced"). Give metric and US units for weights/volumes; temperatures in C and F (plus fan oven).
- Method steps: one action each, numbered, with time AND a visual/doneness cue ("until golden and the edges crisp, 8-10 min"). Start with any preheat/soak/marinate step so nothing is missed.
- Food safety: safe internal temperatures for meat/poultry/fish/eggs (poultry 75 C/165 F, ground meat 71 C/160 F, whole cuts of pork/beef 63 C/145 F + rest, fish 63 C/145 F), cool leftovers within 2 hours, rice not left warm at room temperature.
- Do not claim a recipe is "authentic" or "traditional" unless it is; do not invent a source. If adapting a recipe from a site the user names, rewrite it in your own words and credit the link.

## Step 3. Scaling
- Multiply by factor = new servings / original servings. Convert awkward results to kitchen units (0.375 cup -> 6 tbsp; 1.5 eggs -> 1 large egg + 1 yolk, or beat 2 and use 3/4).
- Do NOT scale linearly: salt, strong spices, chilli and leavening (baking powder/soda, yeast) - scale ~0.75x when doubling or more, then "adjust to taste". Cooking time changes with thickness and pan load, not servings; say "use two trays rather than crowding one" and keep oven temperature the same.
- Baking: scale by weight, keep pan depth similar (state the new pan size; area ratio, e.g. 20 cm round to 23 cm round = x1.3), and warn that cakes/breads above 2x are better made in separate batches.
- Show a small table: ingredient | original | scaled.

## Step 4. Substitutions
Give 1-3 options with the trade-off, and flag allergen changes. Common reliable swaps:
| Missing / avoid | Use | Note |
|---|---|---|
| 1 egg (binding, baking) | 1 tbsp ground flax + 3 tbsp water, rested 5 min | denser; not for meringues |
| Buttermilk 1 cup | 1 cup milk + 1 tbsp lemon juice/vinegar, 5 min | |
| Butter (dairy-free) | same weight plant block or 80% weight of oil | texture changes in pastry |
| Heavy cream (sauce) | full-fat coconut milk or blended cashews | flavor / tree-nut allergen |
| Wheat flour (gluten-free) | GF all-purpose blend + 1/4 tsp xanthan per cup if not included | check oats and soy sauce too (use tamari) |
| Fresh herbs | dried at 1/3 the amount | add earlier in cooking |
| Wine in sauce | stock + 1 tsp vinegar | |
| Peanut / tree nuts | toasted sunflower or pumpkin seeds, seed butter | check "may contain" labels |
Never suggest a swap that introduces an allergen the user listed. Baking chemistry swaps (baking soda vs powder, sugar reductions over 25%) can fail; say so.

## Step 5. Weekly meal plan table
Plan with reuse in mind: cook once, eat twice (roast chicken Monday -> wraps Tuesday), share perishables across meals (one bunch of coriander used in 2-3 dishes), quick meals on busy nights, batch-cook on the free day, a flexible "leftovers / freezer" night.
| Day | Breakfast | Lunch | Dinner | Snack | Prep note |
|---|---|---|---|---|---|
| Mon | Overnight oats (berries) | Leftover chili bowl | Lemon garlic chicken traybake | Apple + peanut butter | Make 2 extra thighs for Tue |
| Tue | ... | Chicken wraps (from Mon) | ... | ... | Soak beans |
Add a per-day approx. calories / protein column only if the user asks for nutrition targets. Then give each new dinner as a recipe (Step 2), or one-line method for very simple items.

## Step 6. Shopping list grouped by aisle
Combine quantities across all recipes (2 onions + 1 onion = 3 onions), convert to what stores sell (packs, cans, bunches: "1 x 400 g can chopped tomatoes"), subtract pantry items the user already has, and mark staples "check pantry".
Aisle order (follow a typical store walk): Produce; Meat & Fish; Dairy & Eggs; Bakery; Pantry (grains, pasta, canned, oils, sauces); Spices & Baking; Frozen; Drinks; Household/Other.
Columns: `Aisle, Item, Quantity, Unit, Used in, Have it?, Est. cost`. Est. cost only if the user gave a budget/region; label it estimated, and give a weekly total.

## Allergy, diet and nutrition caveats (always include the relevant ones)
- Top allergens to check (EU 14 / US 9): milk, eggs, fish, shellfish/crustaceans, tree nuts, peanuts, wheat/gluten, soy, sesame, plus celery, mustard, lupin, molluscs, sulphites in the EU list. Call out hidden sources: soy sauce (wheat), stock cubes (celery, gluten), pesto (nuts, dairy), Worcestershire (fish), oats (cross-contact with gluten), tahini (sesame).
- For severe allergies or celiac disease: "read every label, including 'may contain' warnings; brands change recipes." Avoid cross-contact advice gaps (separate boards, toaster).
- Nutrition numbers you give are **estimates** from typical values, not lab data; state "approx." and per-serving basis. Do not prescribe calorie targets, extreme deficits, or diets for medical conditions (diabetes, kidney disease, pregnancy, eating disorders, children's growth, drug interactions like grapefruit or vitamin K with warfarin). Give general, conservative meals and recommend a doctor or registered dietitian.
- Pregnancy: avoid unpasteurised soft cheese, raw/undercooked eggs/meat/fish, high-mercury fish, liver; only mention when relevant.
- Honey not for infants under 12 months; whole nuts are a choking risk for young children.

## In Synus cloud (no shell)
No scripts or nutrition databases run; skip any shell/Python step and do arithmetic (scaling, combining quantities, cost totals) carefully in-model, double-checking sums.
- Uploads: `read_file` an uploaded recipe (pdf/docx/txt), pantry list or budget sheet (csv/xlsx); `view_image` for a photo of a recipe card or fridge contents (list what you can identify and say what is uncertain). `fetch_url` a recipe page the user links, then rewrite in the format above. `web_search` only if the user asks for nutrition facts or a specific dish you need to check; cite the source.
- Recipe or full meal plan document: `create_file` with `kind: "docx"` (editable) or `kind: "pdf"` (print / fridge), content = Markdown: `#` title, the meal plan table as a Markdown table, `##` per recipe with the Step 2 format, then caveats. Use `kind: "md"` if the user just wants text.
- Shopping list: `create_file` with `kind: "xlsx"` (default; opens in Excel/Sheets, sortable) or `kind: "csv"` if asked, content = CSV text or a Markdown table with the header row first, e.g.
  ```
  Aisle,Item,Quantity,Unit,Used in,Have it?,Est. cost
  Produce,Onions (brown),3,pcs,"Chili; Traybake",,1.20
  Dairy & Eggs,Greek yogurt,500,g,Breakfasts,,2.50
  ```
  Rows sorted by aisle order then item. Write computed values only, no formulas. Quote cells containing commas. Name files by content, e.g. `meal-plan-week-of-2026-11-16.docx`, `shopping-list-week-of-2026-11-16.xlsx`.
- A printable one-page recipe card or menu with design: `create_file kind: "html"` (one complete self-contained document, inline CSS, print `@page` rules); offer it, don't default to it.
- On servers (shell available) you may generate the same files with scripts; the content rules above are unchanged.

## Deliver
1. The meal plan table (in chat and in the file), 2. recipes, 3. shopping list file grouped by aisle, 4. caveats relevant to this user (allergens present, estimates disclaimer), 5. one-line offer: "Want me to swap any meal, cut cost, or scale to more people?"
