import Std

set_option warningAsError true

namespace Campaign

abbrev Field := List Char

def encode : List Field → List Char
  | [] => []
  | f :: fs => Nat.toDigits 10 f.length ++ ':' :: (f ++ ',' :: encode fs)

def size (wire : List Char) : Nat :=
  Nat.ofDigitChars 10 (wire.takeWhile Char.isDigit) 0

def body (wire : List Char) : List Char :=
  (wire.dropWhile Char.isDigit).drop 1

private theorem decimal (n : Nat) : ∀ c ∈ Nat.toDigits 10 n, c.isDigit :=
  fun _ h => Nat.isDigit_of_mem_toDigits (by decide) (by decide) h

@[simp] theorem size_cons (f : Field) (fs : List Field) : size (encode (f :: fs)) = f.length := by
  unfold size
  rw [encode, List.takeWhile_append_of_pos (decimal _)]
  change Nat.ofDigitChars 10 (Nat.toDigits 10 f.length ++ []) 0 = f.length
  simp

@[simp] theorem body_cons (f : Field) (fs : List Field) :
    body (encode (f :: fs)) = f ++ ',' :: encode fs := by
  unfold body
  rw [encode, List.dropWhile_append_of_pos (decimal _)]
  rfl

theorem encode_injective (xs ys : List Field) (h : encode xs = encode ys) : xs = ys := by
  induction xs generalizing ys with
  | nil =>
    cases ys with
    | nil => rfl
    | cons y ys => simp [encode] at h
  | cons x xs ih =>
    cases ys with
    | nil => simp [encode] at h
    | cons y ys =>
      have lengths := congrArg size h
      simp only [size_cons] at lengths
      have parts := congrArg body h
      simp only [body_cons] at parts
      obtain ⟨fields, tails⟩ := List.append_inj parts lengths
      rw [fields, ih ys (List.cons.inj tails).2]

def byteFields (xs : List (List UInt8)) := xs.map (List.map Char.ofUInt8)

theorem bytes_roundtrip (xs : List (List UInt8)) :
    (byteFields xs).map (List.map Char.toUInt8) = xs := by
  have cancel (a : List UInt8) : (a.map Char.ofUInt8).map Char.toUInt8 = a := by
    induction a with
    | nil => rfl
    | cons b bs ih =>
      simp only [List.map_cons, ih, Char.ofUInt8, Char.toUInt8, UInt8.toUInt8_toUInt32]
  induction xs with
  | nil => rfl
  | cons a as ih =>
    change (a.map Char.ofUInt8).map Char.toUInt8 ::
      (byteFields as).map (List.map Char.toUInt8) = a :: as
    rw [cancel, ih]

theorem byte_encoding_injective (xs ys : List (List UInt8))
    (h : encode (byteFields xs) = encode (byteFields ys)) : xs = ys := by
  have equal := congrArg (List.map (List.map Char.toUInt8)) (encode_injective _ _ h)
  simpa only [bytes_roundtrip] using equal

def bucket (id n : Nat) := id % n

def project (parts i : Nat) (values : Nat → Option α) (id : Nat) : Option α :=
  if bucket id parts = i then values id else none

def merge (parts : Nat) (shards : Nat → Nat → Option α) (id : Nat) : Option α :=
  shards (bucket id parts) id

theorem shard_partition (id n : Nat) (hn : 0 < n) :
    bucket id n < n ∧ ∀ i j, bucket id n = i → bucket id n = j → i = j := by
  exact ⟨Nat.mod_lt id hn, fun _ _ a b => a.symm.trans b⟩

theorem merge_restores (n : Nat) (values : Nat → Option α) :
    merge n (fun i => project n i values) = values := by
  funext id
  simp [merge, project]

theorem classify_merge (n : Nat) (values : Nat → Option α) (classify : α → β) (id : Nat) :
    merge n (fun i k => (project n i values k).map classify) id =
      (values id).map classify := by
  simp [merge, project]

inductive Phase where
  | queued | running | completed | interrupted
  deriving DecidableEq, Repr

inductive Event where
  | start | finish | interrupt
  deriving DecidableEq, Repr

def step (cap : Nat) (s : Phase × Nat) (event : Event) : Phase × Nat :=
  match s.1, event with
  | .queued, .start => if s.2 < cap then (.running, s.2 + 1) else s
  | .running, .finish => (.completed, s.2 - 1)
  | .running, .interrupt => (.interrupted, s.2 - 1)
  | .queued, .interrupt => (.interrupted, s.2)
  | _, _ => s

theorem step_bounded (cap n : Nat) (p : Phase) (e : Event) (h : n ≤ cap) :
    (step cap (p,n) e).2 ≤ cap := by
  cases p <;> cases e <;> simp [step] <;> (try split) <;> (try simp_all) <;> omega

theorem schedule_bounded (cap : Nat) (events : List Event) (s : Phase × Nat) (h : s.2 ≤ cap) :
    (events.foldl (step cap) s).2 ≤ cap := by
  induction events generalizing s with
  | nil => exact h
  | cons e es ih => exact ih _ (step_bounded cap _ _ e h)

def terminal (p : Phase) : Prop := p = .completed ∨ p = .interrupted

theorem terminal_absorbs (cap : Nat) (p : Phase) (n : Nat) (events : List Event) (h : terminal p) :
    events.foldl (step cap) (p,n) = (p,n) := by
  rcases h with rfl | rfl <;>
    induction events with
    | nil => rfl
    | cons e es ih => cases e <;> exact ih

theorem finalize_once (cap : Nat) (s : Phase × Nat) (events : List Event) :
    let last := step cap s .interrupt
    terminal last.1 ∧ events.foldl (step cap) last = last := by
  have h : terminal (step cap s .interrupt).1 := by
    obtain ⟨p,n⟩ := s
    cases p <;> simp [terminal, step]
  exact ⟨h, terminal_absorbs cap _ _ events h⟩

structure Pool (jobs : Nat) where
  phase : Fin jobs → Phase
  active : Nat

def dispatch (cap : Nat) (s : Pool jobs) (event : Fin jobs × Event) : Pool jobs :=
  let changed := step cap (s.phase event.1, s.active) event.2
  ⟨fun i => if i = event.1 then changed.1 else s.phase i, changed.2⟩

theorem pool_bounded (cap : Nat) (events : List (Fin jobs × Event)) (s : Pool jobs)
    (h : s.active ≤ cap) : (events.foldl (dispatch cap) s).active ≤ cap := by
  induction events generalizing s with
  | nil => exact h
  | cons e es ih => exact ih _ (step_bounded cap _ _ e.2 h)

theorem terminal_job_persists (cap : Nat) (i : Fin jobs) (events : List (Fin jobs × Event))
    (s : Pool jobs) (h : terminal (s.phase i)) :
    (events.foldl (dispatch cap) s).phase i = s.phase i := by
  induction events generalizing s with
  | nil => rfl
  | cons e es ih =>
    have same : (dispatch cap s e).phase i = s.phase i := by
      by_cases hi : i = e.1
      · have keep := terminal_absorbs cap _ s.active [e.2] h
        simpa [dispatch, ← hi] using congrArg Prod.fst keep
      · simp [dispatch, hi]
    have still : terminal ((dispatch cap s e).phase i) := by rwa [same]
    exact (ih _ still).trans same

def reusable (stored current : List Field) : Bool := decide (stored = current)

theorem cache_requires_all_inputs (a b : List Field) :
    reusable a b = true ↔ a = b := by simp [reusable]

def phaseCode : Phase → Nat
  | .queued => 0
  | .running => 1
  | .completed => 2
  | .interrupted => 3

def vectors : List String := Id.run do
  let fields := byteFields [[], [58,44], [195,169], [255]]
  let bytes := (encode fields).map (fun c => toString c.toNat)
  let mut rows := ["encoded " ++ String.intercalate " " bytes]
  for id in [0,1,2,255,256,18446744073709551615] do
    rows := rows ++ [s!"shard {id} {bucket id 3 + 1}"]
  let phases := [Phase.queued, .running, .completed, .interrupted]
  for p in phases do
    let s := (p, if p = .running then 1 else 0)
    for e in [Event.start, .finish, .interrupt] do
      let t := step 1 s e
      rows := rows ++ [s!"step {phaseCode p} {phaseCode t.1} {t.2}"]
  for xs in [fields, fields.reverse, [], fields ++ [[]]] do
    rows := rows ++ [s!"reuse {reusable fields xs}"]
  return rows

#print axioms encode_injective
#print axioms byte_encoding_injective
#print axioms shard_partition
#print axioms merge_restores
#print axioms classify_merge
#print axioms schedule_bounded
#print axioms terminal_absorbs
#print axioms finalize_once
#print axioms pool_bounded
#print axioms terminal_job_persists
#print axioms cache_requires_all_inputs

end Campaign

def main : IO Unit := do
  let expected ← IO.FS.readFile "proofs/vectors.txt"
  unless expected = String.intercalate "\n" Campaign.vectors ++ "\n" do
    throw (IO.userError "campaign model differs from the Go refinement vectors")
